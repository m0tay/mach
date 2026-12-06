// Package dockerapi provides the small subset of the Docker Engine API used by
// the Mach dashboard.
package dockerapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Client struct {
	socket string
	http   *http.Client

	mu      sync.Mutex
	version string
}

type Container struct {
	ID, Name, Image, State, Status, Ports string
	Created                               time.Time
}

type Image struct {
	ID, Repository, Tag string
	Size                int64
	Created             time.Time
	Containers          int
}

func New(socket string) *Client {
	return &Client{
		socket: socket,
		http: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
		}},
	}
}

func (c *Client) Ping(ctx context.Context) error {
	c.mu.Lock()
	if c.version != "" {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	resp, err := c.do(ctx, http.MethodGet, "/_ping", false, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := checkResponse(resp); err != nil {
		return err
	}
	version := resp.Header.Get("API-Version")
	if version == "" {
		return errors.New("docker engine did not provide API-Version")
	}
	c.mu.Lock()
	if c.version == "" {
		c.version = version
	}
	c.mu.Unlock()
	return nil
}

func (c *Client) Containers(ctx context.Context, all bool) ([]Container, error) {
	var result []struct {
		ID                   string   `json:"Id"`
		Names                []string `json:"Names"`
		Image, State, Status string
		Created              int64
		Ports                []struct {
			IP      string `json:"IP"`
			Private uint16 `json:"PrivatePort"`
			Public  uint16 `json:"PublicPort"`
			Type    string `json:"Type"`
		} `json:"Ports"`
	}
	query := url.Values{"all": {strconv.FormatBool(all)}}
	if err := c.getJSON(ctx, "/containers/json?"+query.Encode(), &result); err != nil {
		return nil, err
	}
	containers := make([]Container, 0, len(result))
	for _, item := range result {
		name := ""
		if len(item.Names) > 0 {
			name = strings.TrimPrefix(item.Names[0], "/")
		}
		ports := make([]string, 0, len(item.Ports))
		for _, port := range item.Ports {
			value := strconv.Itoa(int(port.Private)) + "/" + port.Type
			if port.Public != 0 {
				value = port.IP + ":" + strconv.Itoa(int(port.Public)) + "->" + value
			}
			ports = append(ports, value)
		}
		containers = append(containers, Container{ID: item.ID, Name: name, Image: item.Image,
			State: item.State, Status: item.Status, Ports: strings.Join(ports, ", "), Created: time.Unix(item.Created, 0)})
	}
	return containers, nil
}

func (c *Client) Images(ctx context.Context) ([]Image, error) {
	var result []struct {
		ID            string   `json:"Id"`
		RepoTags      []string `json:"RepoTags"`
		Size, Created int64
		Containers    int
	}
	if err := c.getJSON(ctx, "/images/json", &result); err != nil {
		return nil, err
	}
	images := make([]Image, 0, len(result))
	for _, item := range result {
		tags := item.RepoTags
		if len(tags) == 0 {
			tags = []string{"<none>:<none>"}
		}
		for _, repoTag := range tags {
			repository, tag := splitTag(repoTag)
			images = append(images, Image{ID: item.ID, Repository: repository, Tag: tag,
				Size: item.Size, Created: time.Unix(item.Created, 0), Containers: item.Containers})
		}
	}
	return images, nil
}

func splitTag(value string) (string, string) {
	if value == "<none>:<none>" {
		return "<none>", "<none>"
	}
	colon := strings.LastIndex(value, ":")
	slash := strings.LastIndex(value, "/")
	if colon <= slash {
		return value, "<none>"
	}
	return value[:colon], value[colon+1:]
}

func (c *Client) Start(ctx context.Context, id string) error {
	return c.action(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start")
}
func (c *Client) Stop(ctx context.Context, id string) error {
	return c.action(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/stop")
}
func (c *Client) Restart(ctx context.Context, id string) error {
	return c.action(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/restart")
}

func (c *Client) RemoveContainer(ctx context.Context, id string, force bool) error {
	return c.action(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id)+"?force="+strconv.FormatBool(force))
}

func (c *Client) RemoveImage(ctx context.Context, id string, force bool) error {
	return c.action(ctx, http.MethodDelete, "/images/"+url.PathEscape(id)+"?force="+strconv.FormatBool(force))
}

func (c *Client) Logs(ctx context.Context, id string, tail int) (string, error) {
	inspect, err := c.inspect(ctx, "container", id)
	if err != nil {
		return "", err
	}
	var metadata struct {
		Config struct {
			TTY bool `json:"Tty"`
		} `json:"Config"`
	}
	if err := json.Unmarshal(inspect, &metadata); err != nil {
		return "", fmt.Errorf("decode container inspect: %w", err)
	}
	query := url.Values{"stdout": {"1"}, "stderr": {"1"}, "tail": {strconv.Itoa(tail)}, "timestamps": {"0"}}
	resp, err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs?"+query.Encode(), true, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if err := checkResponse(resp); err != nil {
		return "", err
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if metadata.Config.TTY {
		return string(body), nil
	}
	return demux(body)
}

func (c *Client) Inspect(ctx context.Context, kind, id string) (string, error) {
	body, err := c.inspect(ctx, kind, id)
	if err != nil {
		return "", err
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, body, "", "  "); err != nil {
		return "", fmt.Errorf("decode %s inspect: %w", kind, err)
	}
	return pretty.String(), nil
}

func (c *Client) inspect(ctx context.Context, kind, id string) ([]byte, error) {
	var endpoint string
	switch kind {
	case "container":
		endpoint = "/containers/" + url.PathEscape(id) + "/json"
	case "image":
		endpoint = "/images/" + url.PathEscape(id) + "/json"
	default:
		return nil, fmt.Errorf("unsupported inspect kind %q", kind)
	}
	var body json.RawMessage
	if err := c.getJSON(ctx, endpoint, &body); err != nil {
		return nil, err
	}
	return body, nil
}

func demux(body []byte) (string, error) {
	var output bytes.Buffer
	for len(body) > 0 {
		if len(body) < 8 {
			return "", errors.New("invalid Docker log stream header")
		}
		size := binary.BigEndian.Uint32(body[4:8])
		body = body[8:]
		if uint64(size) > uint64(len(body)) {
			return "", errors.New("invalid Docker log stream frame")
		}
		output.Write(body[:size])
		body = body[size:]
	}
	return output.String(), nil
}

func (c *Client) action(ctx context.Context, method, endpoint string) error {
	resp, err := c.do(ctx, method, endpoint, true, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return checkResponse(resp)
}

func (c *Client) getJSON(ctx context.Context, endpoint string, target any) error {
	resp, err := c.do(ctx, http.MethodGet, endpoint, true, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := checkResponse(resp); err != nil {
		return err
	}
	return json.NewDecoder(resp.Body).Decode(target)
}

func (c *Client) do(ctx context.Context, method, endpoint string, versioned bool, body io.Reader) (*http.Response, error) {
	if versioned {
		if err := c.Ping(ctx); err != nil {
			return nil, err
		}
		c.mu.Lock()
		endpoint = "/v" + c.version + endpoint
		c.mu.Unlock()
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path.Clean("/"+endpoint), body)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, fmt.Errorf("docker engine not reachable at %s: %w", c.socket, err)
	}
	return resp, nil
}

func checkResponse(resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var message struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &message) == nil && message.Message != "" {
		return fmt.Errorf("docker API error (%s): %s", resp.Status, message.Message)
	}
	return fmt.Errorf("docker API error (%s): %s", resp.Status, strings.TrimSpace(string(body)))
}
