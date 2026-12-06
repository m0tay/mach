// Package kubeapi provides the small Kubernetes API surface used by Mach's TUI.
package kubeapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/m0tay/mach/internal/kubecontext"
	"go.yaml.in/yaml/v3"
)

type Client struct {
	server string
	http   *http.Client
}

type Pod struct {
	Namespace, Name, Ready, Status, Node, IP string
	Restarts                                 int
	Created                                  time.Time
}
type Deployment struct {
	Namespace, Name, Ready string
	UpToDate, Available    int
	Created                time.Time
}
type Service struct {
	Namespace, Name, Type, ClusterIP, ExternalIP, Ports string
	Created                                             time.Time
}
type Node struct {
	Name, Status, Roles, Version, InternalIP string
	Created                                  time.Time
}

func New(spec kubecontext.Spec) (*Client, error) {
	if spec.Server == "" {
		return nil, errors.New("kubernetes server is required")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(spec.CertificateAuthority) {
		return nil, errors.New("invalid Kubernetes certificate authority")
	}
	certificate, err := tls.X509KeyPair(spec.ClientCertificate, spec.ClientKey)
	if err != nil {
		return nil, fmt.Errorf("load Kubernetes client certificate: %w", err)
	}
	return &Client{server: strings.TrimRight(spec.Server, "/"), http: &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12},
	}}}, nil
}

type metadata struct {
	Namespace, Name   string
	CreationTimestamp time.Time  `json:"creationTimestamp"`
	DeletionTimestamp *time.Time `json:"deletionTimestamp"`
	Labels            map[string]string
}

func (c *Client) Pods(ctx context.Context) ([]Pod, error) {
	var list struct {
		Items []struct {
			Metadata metadata `json:"metadata"`
			Spec     struct {
				NodeName string `json:"nodeName"`
			} `json:"spec"`
			Status struct {
				Phase                 string
				PodIP                 string            `json:"podIP"`
				InitContainerStatuses []containerStatus `json:"initContainerStatuses"`
				ContainerStatuses     []containerStatus `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := c.getJSON(ctx, "/api/v1/pods", &list); err != nil {
		return nil, err
	}
	items := make([]Pod, 0, len(list.Items))
	for _, item := range list.Items {
		ready, restarts := 0, 0
		status := item.Status.Phase
		for _, container := range item.Status.ContainerStatuses {
			if container.Ready {
				ready++
			}
			restarts += container.RestartCount
			if container.State.Waiting.Reason != "" {
				status = container.State.Waiting.Reason
			}
			if container.State.Terminated.Reason != "" {
				status = container.State.Terminated.Reason
			}
		}
		for _, container := range item.Status.InitContainerStatuses {
			restarts += container.RestartCount
			if container.State.Waiting.Reason != "" {
				status = container.State.Waiting.Reason
			}
			if container.State.Terminated.Reason != "" {
				status = container.State.Terminated.Reason
			}
		}
		if item.Metadata.DeletionTimestamp != nil {
			status = "Terminating"
		}
		items = append(items, Pod{item.Metadata.Namespace, item.Metadata.Name, fmt.Sprintf("%d/%d", ready, len(item.Status.ContainerStatuses)), status, item.Spec.NodeName, item.Status.PodIP, restarts, item.Metadata.CreationTimestamp})
	}
	return items, nil
}

type containerStatus struct {
	Ready        bool
	RestartCount int `json:"restartCount"`
	State        struct{ Waiting, Terminated struct{ Reason string } }
}

func (c *Client) Deployments(ctx context.Context) ([]Deployment, error) {
	var list struct {
		Items []struct {
			Metadata metadata
			Spec     struct{ Replicas int }
			Status   struct{ Replicas, ReadyReplicas, UpdatedReplicas, AvailableReplicas int }
		} `json:"items"`
	}
	if err := c.getJSON(ctx, "/apis/apps/v1/deployments", &list); err != nil {
		return nil, err
	}
	items := make([]Deployment, 0, len(list.Items))
	for _, item := range list.Items {
		items = append(items, Deployment{item.Metadata.Namespace, item.Metadata.Name, fmt.Sprintf("%d/%d", item.Status.ReadyReplicas, item.Spec.Replicas), item.Status.UpdatedReplicas, item.Status.AvailableReplicas, item.Metadata.CreationTimestamp})
	}
	return items, nil
}

func (c *Client) Services(ctx context.Context) ([]Service, error) {
	var list struct {
		Items []struct {
			Metadata metadata
			Spec     struct {
				Type, ClusterIP string
				ExternalIPs     []string
				Ports           []struct {
					Port     int
					NodePort int `json:"nodePort"`
					Protocol string
				}
			}
			Status struct {
				LoadBalancer struct {
					Ingress []struct{ IP, Hostname string }
				}
			}
		} `json:"items"`
	}
	if err := c.getJSON(ctx, "/api/v1/services", &list); err != nil {
		return nil, err
	}
	items := make([]Service, 0, len(list.Items))
	for _, item := range list.Items {
		external := strings.Join(item.Spec.ExternalIPs, ",")
		if len(item.Status.LoadBalancer.Ingress) > 0 {
			values := make([]string, 0, len(item.Status.LoadBalancer.Ingress))
			for _, ingress := range item.Status.LoadBalancer.Ingress {
				values = append(values, first(ingress.IP, ingress.Hostname))
			}
			external = strings.Join(values, ",")
		}
		ports := make([]string, 0, len(item.Spec.Ports))
		for _, port := range item.Spec.Ports {
			value := fmt.Sprintf("%d/%s", port.Port, port.Protocol)
			if port.NodePort != 0 {
				value = fmt.Sprintf("%d:%d/%s", port.Port, port.NodePort, port.Protocol)
			}
			ports = append(ports, value)
		}
		items = append(items, Service{item.Metadata.Namespace, item.Metadata.Name, item.Spec.Type, item.Spec.ClusterIP, external, strings.Join(ports, ","), item.Metadata.CreationTimestamp})
	}
	return items, nil
}

func (c *Client) Nodes(ctx context.Context) ([]Node, error) {
	var list struct {
		Items []struct {
			Metadata metadata
			Spec     struct{ Unschedulable bool }
			Status   struct {
				Conditions []struct{ Type, Status string }
				Addresses  []struct{ Type, Address string }
				NodeInfo   struct {
					KubeletVersion string `json:"kubeletVersion"`
				}
			}
		} `json:"items"`
	}
	if err := c.getJSON(ctx, "/api/v1/nodes", &list); err != nil {
		return nil, err
	}
	items := make([]Node, 0, len(list.Items))
	for _, item := range list.Items {
		status := "NotReady"
		for _, condition := range item.Status.Conditions {
			if condition.Type == "Ready" && condition.Status == "True" {
				status = "Ready"
			}
		}
		if item.Spec.Unschedulable {
			status = "SchedulingDisabled"
		}
		roles := make([]string, 0)
		for label := range item.Metadata.Labels {
			if strings.HasPrefix(label, "node-role.kubernetes.io/") {
				roles = append(roles, strings.TrimPrefix(label, "node-role.kubernetes.io/"))
			}
		}
		if len(roles) == 0 {
			roles = append(roles, "<none>")
		}
		sort.Strings(roles)
		internalIP := ""
		for _, address := range item.Status.Addresses {
			if address.Type == "InternalIP" {
				internalIP = address.Address
				break
			}
		}
		items = append(items, Node{item.Metadata.Name, status, strings.Join(roles, ","), item.Status.NodeInfo.KubeletVersion, internalIP, item.Metadata.CreationTimestamp})
	}
	return items, nil
}

func (c *Client) PodLogs(ctx context.Context, namespace, name string, tail int) (string, error) {
	path := fmt.Sprintf("/api/v1/namespaces/%s/pods/%s/log?tailLines=%d", url.PathEscape(namespace), url.PathEscape(name), tail)
	data, err := c.request(ctx, http.MethodGet, path, "", nil)
	return string(data), err
}

func (c *Client) DeletePod(ctx context.Context, namespace, name string) error {
	_, err := c.request(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/namespaces/%s/pods/%s", url.PathEscape(namespace), url.PathEscape(name)), "", nil)
	return err
}

func (c *Client) RestartDeployment(ctx context.Context, namespace, name string) error {
	body := []byte(fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":%q}}}}}`, time.Now().Format(time.RFC3339)))
	_, err := c.request(ctx, http.MethodPatch, fmt.Sprintf("/apis/apps/v1/namespaces/%s/deployments/%s", url.PathEscape(namespace), url.PathEscape(name)), "application/strategic-merge-patch+json", body)
	return err
}

func (c *Client) Get(ctx context.Context, kind, namespace, name string) (string, error) {
	var path string
	switch kind {
	case "pod", "service":
		path = fmt.Sprintf("/api/v1/namespaces/%s/%ss/%s", url.PathEscape(namespace), kind, url.PathEscape(name))
	case "deployment":
		path = fmt.Sprintf("/apis/apps/v1/namespaces/%s/deployments/%s", url.PathEscape(namespace), url.PathEscape(name))
	case "node":
		path = "/api/v1/nodes/" + url.PathEscape(name)
	default:
		return "", fmt.Errorf("unsupported Kubernetes resource kind %q", kind)
	}
	data, err := c.request(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return "", err
	}
	var object map[string]any
	if err := json.Unmarshal(data, &object); err != nil {
		return "", fmt.Errorf("decode Kubernetes object: %w", err)
	}
	if metadata, ok := object["metadata"].(map[string]any); ok {
		delete(metadata, "managedFields")
	}
	yamlData, err := yaml.Marshal(object)
	if err != nil {
		return "", fmt.Errorf("encode Kubernetes YAML: %w", err)
	}
	return string(yamlData), nil
}

func Age(t, now time.Time) string {
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
}

func (c *Client) getJSON(ctx context.Context, path string, value any) error {
	data, err := c.request(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("decode Kubernetes response: %w", err)
	}
	return nil
}

func (c *Client) request(ctx context.Context, method, path, contentType string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.server+path, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("kubernetes API not reachable at %s", c.server)
	}
	defer response.Body.Close()
	data, readErr := io.ReadAll(response.Body)
	if readErr != nil {
		return nil, readErr
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var status struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &status)
		if status.Message == "" {
			status.Message = response.Status
		}
		return nil, errors.New(status.Message)
	}
	return data, nil
}

func first(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
