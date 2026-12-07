package kubeapi

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/m0tay/mach/internal/kubecontext"
)

func p14KubeResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func p14KubeClient(body string) *Client {
	return &Client{server: "https://fixture", http: &http.Client{Transport: u9KubeTransport(func(r *http.Request) (*http.Response, error) {
		return p14KubeResponse(body), nil
	})}}
}

func TestP14KubeNewAndResourceBranches(t *testing.T) {
	for _, spec := range []struct {
		name, server  string
		ca, cert, key []byte
	}{
		{"missing server", "", nil, nil, nil},
		{"bad ca", "https://kube", []byte("bad"), nil, nil},
		{"bad keypair", "https://kube", []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"), []byte("bad"), []byte("bad")},
	} {
		t.Run(spec.name, func(t *testing.T) {
			if _, err := New(kubecontext.Spec{Server: spec.server, CertificateAuthority: spec.ca, ClientCertificate: spec.cert, ClientKey: spec.key}); err == nil {
				t.Fatal("invalid Kubernetes spec accepted")
			}
		})
	}
	client := p14KubeClient(`{"items":[{"metadata":{"namespace":"ns","name":"pod","deletionTimestamp":"2026-01-01T00:00:00Z"},"spec":{"nodeName":"n"},"status":{"phase":"Pending","podIP":"10.0.0.2","containerStatuses":[{"ready":true,"restartCount":2,"state":{"waiting":{"reason":"Waiting"},"terminated":{"reason":"Done"}}}],"initContainerStatuses":[{"restartCount":3,"state":{"waiting":{"reason":"Init"}}}]}}]}`)
	pods, err := client.Pods(t.Context())
	if err != nil || len(pods) != 1 || pods[0].Status != "Terminating" || pods[0].Ready != "1/1" || pods[0].Restarts != 5 {
		t.Fatalf("pods=%+v err=%v", pods, err)
	}
	client = p14KubeClient(`{"items":[{"metadata":{"namespace":"ns","name":"d"},"spec":{"replicas":3},"status":{"readyReplicas":2,"updatedReplicas":3,"availableReplicas":1}}]}`)
	if got, err := client.Deployments(t.Context()); err != nil || got[0].Ready != "2/3" {
		t.Fatalf("deployments=%+v err=%v", got, err)
	}
	client = p14KubeClient(`{"items":[{"metadata":{"namespace":"ns","name":"svc"},"spec":{"type":"LoadBalancer","clusterIP":"10.0.0.1","externalIPs":["1.1.1.1"],"ports":[{"port":80,"protocol":"TCP"},{"port":443,"nodePort":30443,"protocol":"TCP"}]},"status":{"loadBalancer":{"ingress":[{"hostname":"lb.example"},{"ip":"2.2.2.2"}]}}}]}`)
	services, err := client.Services(t.Context())
	if err != nil || services[0].ExternalIP != "lb.example,2.2.2.2" || services[0].Ports != "80/TCP,443:30443/TCP" {
		t.Fatalf("services=%+v err=%v", services, err)
	}
	client = p14KubeClient(`{"items":[{"metadata":{"name":"n","labels":{"node-role.kubernetes.io/worker":""}},"spec":{"unschedulable":true},"status":{"conditions":[{"type":"Ready","status":"True"}],"addresses":[{"type":"InternalIP","address":"10.0.0.3"}],"nodeInfo":{"kubeletVersion":"v1"}}},{"metadata":{"name":"plain"},"status":{}}]}`)
	nodes, err := client.Nodes(t.Context())
	if err != nil || nodes[0].Status != "SchedulingDisabled" || nodes[1].Roles != "<none>" || nodes[0].InternalIP != "10.0.0.3" {
		t.Fatalf("nodes=%+v err=%v", nodes, err)
	}
}

func TestP14KubeRequestAndGetErrors(t *testing.T) {
	c := p14KubeClient("not-json")
	if _, err := c.Pods(t.Context()); err == nil {
		t.Fatal("bad list accepted")
	}
	if _, err := (&Client{server: "://bad", http: http.DefaultClient}).Get(t.Context(), "pod", "n", "x"); err == nil {
		t.Fatal("bad URL accepted")
	}
	if _, err := p14KubeClient(`{"metadata":{}}`).Get(t.Context(), "nope", "", ""); err == nil {
		t.Fatal("unknown kind accepted")
	}
	if _, err := p14KubeClient(`{"metadata":null}`).Get(t.Context(), "pod", "n", "x"); err != nil {
		t.Fatal(err)
	}
}
