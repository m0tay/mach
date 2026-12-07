package kubeapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/kubecontext"
)

type u9KubeTransport func(*http.Request) (*http.Response, error)

func (f u9KubeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func u9KubeResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func u9KubeClient(fn u9KubeTransport) *Client {
	return &Client{server: "https://fixture", http: &http.Client{Transport: fn}}
}

func TestU9KubeAPIRequestErrorsAndKinds(t *testing.T) {
	if _, err := New(kubecontext.Spec{}); err == nil {
		t.Fatal("invalid spec accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := u9KubeClient(func(r *http.Request) (*http.Response, error) { return nil, context.Canceled })
	if _, err := c.Pods(ctx); err == nil {
		t.Fatal("cancel error was lost")
	}
	for _, kind := range []string{"pod", "service", "deployment", "node"} {
		c := u9KubeClient(func(r *http.Request) (*http.Response, error) {
			return u9KubeResponse(200, `{"metadata":{"name":"x","managedFields":[{}]}}`), nil
		})
		if got, err := c.Get(t.Context(), kind, "ns", "x"); err != nil || !strings.Contains(got, "name: x") || strings.Contains(got, "managedFields") {
			t.Fatalf("kind %s: %q %v", kind, got, err)
		}
	}
	if _, err := u9KubeClient(nil).Get(t.Context(), "secret", "", ""); err == nil {
		t.Fatal("unknown kind accepted")
	}
	if _, err := u9KubeClient(func(*http.Request) (*http.Response, error) { return u9KubeResponse(200, "not-json"), nil }).Get(t.Context(), "pod", "ns", "x"); err == nil {
		t.Fatal("bad object accepted")
	}
}

func TestU9KubeAPIHTTPFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{{"message", `{"message":"denied"}`, 403}, {"plain", "unavailable", 503}, {"bad json", "not-json", 200}} {
		t.Run(tc.name, func(t *testing.T) {
			c := u9KubeClient(func(*http.Request) (*http.Response, error) { return u9KubeResponse(tc.status, tc.body), nil })
			if _, err := c.Get(t.Context(), "pod", "ns", "x"); err == nil {
				t.Fatal("expected request error")
			}
		})
	}
	c := u9KubeClient(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPatch || r.Method == http.MethodDelete {
			return u9KubeResponse(204, ""), nil
		}
		return u9KubeResponse(200, `{"metadata":{}}`), nil
	})
	if err := c.DeletePod(t.Context(), "n/s", "p?x"); err != nil {
		t.Fatal(err)
	}
	if err := c.RestartDeployment(t.Context(), "ns", "web"); err != nil {
		t.Fatal(err)
	}
	if got := Age(stringsToTime("2026-12-07T00:00:00Z"), stringsToTime("2026-12-06T00:00:00Z")); got != "0s" {
		t.Fatalf("future age=%q", got)
	}
}

func stringsToTime(value string) (result time.Time) {
	result, _ = time.Parse(time.RFC3339, value)
	return
}
