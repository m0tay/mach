package dockerapi

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestP14DockerClientEdges(t *testing.T) {
	c := New("/private/tmp/mg-P14/no-such.sock")
	if c == nil {
		t.Fatal("New returned nil")
	}
	if err := c.Ping(t.Context()); err == nil {
		t.Fatal("unreachable engine accepted")
	}
	c = u9Client(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/_ping" {
			p := u9Response(200, "")
			p.Header.Set("API-Version", "1")
			return p, nil
		}
		if strings.HasSuffix(r.URL.Path, "/json") {
			return u9Response(200, "not-json"), nil
		}
		return u9Response(200, ""), nil
	})
	if _, err := c.Inspect(t.Context(), "container", "x"); err == nil {
		t.Fatal("invalid inspect accepted")
	}
	if _, err := c.Logs(t.Context(), "x", 1); err == nil {
		t.Fatal("invalid log metadata accepted")
	}
	if err := checkResponse(&http.Response{StatusCode: 204, Status: "204 No Content", Body: io.NopCloser(strings.NewReader(""))}); err != nil {
		t.Fatal(err)
	}
}
