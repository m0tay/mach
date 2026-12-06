package kubeapi

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/kubecontext"
)

func TestClientResourcesAndActions(t *testing.T) {
	var patchBody map[string]any
	clientCA, _, clientCert, clientKey := clientCertificate(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/pods":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"namespace":"default","name":"crash","creationTimestamp":"2026-12-01T00:00:00Z"},"spec":{"nodeName":"node-a"},"status":{"phase":"Running","podIP":"10.0.0.2","containerStatuses":[{"ready":false,"restartCount":4,"state":{"waiting":{"reason":"CrashLoopBackOff"}}},{"ready":true,"restartCount":1,"state":{}}]}},{"metadata":{"namespace":"default","name":"done","creationTimestamp":"2026-12-01T00:00:00Z"},"status":{"phase":"Succeeded","containerStatuses":[{"ready":true,"restartCount":0,"state":{"terminated":{"reason":"Completed"}}}]}},{"metadata":{"namespace":"default","name":"gone","deletionTimestamp":"2026-12-05T00:00:00Z","creationTimestamp":"2026-12-01T00:00:00Z"},"status":{"phase":"Running","containerStatuses":[]}}]}`))
		case "GET /apis/apps/v1/deployments":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"namespace":"default","name":"web","creationTimestamp":"2026-12-01T00:00:00Z"},"spec":{"replicas":3},"status":{"replicas":2,"readyReplicas":2,"updatedReplicas":2,"availableReplicas":1}}]}`))
		case "GET /api/v1/services":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"namespace":"default","name":"web","creationTimestamp":"2026-12-01T00:00:00Z"},"spec":{"type":"NodePort","clusterIP":"10.0.0.10","ports":[{"port":80,"nodePort":30080,"protocol":"TCP"},{"port":443,"protocol":"TCP"}],"externalIPs":["1.2.3.4"]}}]}`))
		case "GET /api/v1/nodes":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"node-a","labels":{"node-role.kubernetes.io/control-plane":""},"creationTimestamp":"2026-12-01T00:00:00Z"},"status":{"conditions":[{"type":"Ready","status":"True"}],"addresses":[{"type":"InternalIP","address":"192.168.1.2"}],"nodeInfo":{"kubeletVersion":"v1.31.0"}}}]}`))
		case "GET /api/v1/namespaces/default/pods/crash/log":
			if r.URL.Query().Get("tailLines") != "7" {
				t.Errorf("tailLines = %q", r.URL.Query().Get("tailLines"))
			}
			_, _ = w.Write([]byte("log line\n"))
		case "DELETE /api/v1/namespaces/default/pods/crash":
			w.WriteHeader(http.StatusAccepted)
		case "PATCH /apis/apps/v1/namespaces/default/deployments/web":
			if r.Header.Get("Content-Type") != "application/strategic-merge-patch+json" {
				t.Errorf("content type = %q", r.Header.Get("Content-Type"))
			}
			_ = json.NewDecoder(r.Body).Decode(&patchBody)
			w.WriteHeader(http.StatusAccepted)
		case "GET /api/v1/namespaces/default/pods/crash":
			_, _ = w.Write([]byte(`{"apiVersion":"v1","metadata":{"name":"crash","managedFields":[{"manager":"kube"}]},"spec":{"nodeName":"node-a"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	server.TLS.ClientAuth = tls.RequireAndVerifyClientCert
	server.TLS.ClientCAs = clientCA
	defer server.Close()
	serverPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	c, err := New(kubecontext.Spec{Server: server.URL, CertificateAuthority: serverPEM, ClientCertificate: clientCert, ClientKey: clientKey})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	pods, err := c.Pods(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pods[0].Ready != "1/2" || pods[0].Status != "CrashLoopBackOff" || pods[0].Restarts != 5 || pods[1].Status != "Completed" || pods[2].Status != "Terminating" {
		t.Fatalf("pods = %+v", pods)
	}
	deployments, err := c.Deployments(ctx)
	if err != nil || deployments[0].Ready != "2/3" || deployments[0].UpToDate != 2 || deployments[0].Available != 1 {
		t.Fatalf("deployments = %+v, err=%v", deployments, err)
	}
	services, err := c.Services(ctx)
	if err != nil || services[0].Ports != "80:30080/TCP,443/TCP" || services[0].ExternalIP != "1.2.3.4" {
		t.Fatalf("services = %+v, err=%v", services, err)
	}
	nodes, err := c.Nodes(ctx)
	if err != nil || nodes[0].Roles != "control-plane" || nodes[0].Status != "Ready" || nodes[0].InternalIP != "192.168.1.2" {
		t.Fatalf("nodes = %+v, err=%v", nodes, err)
	}
	logs, err := c.PodLogs(ctx, "default", "crash", 7)
	if err != nil || logs != "log line\n" {
		t.Fatalf("logs = %q, err=%v", logs, err)
	}
	if err := c.DeletePod(ctx, "default", "crash"); err != nil {
		t.Fatal(err)
	}
	if err := c.RestartDeployment(ctx, "default", "web"); err != nil {
		t.Fatal(err)
	}
	annotation, ok := patchBody["spec"].(map[string]any)["template"].(map[string]any)["metadata"].(map[string]any)["annotations"].(map[string]any)["kubectl.kubernetes.io/restartedAt"].(string)
	if !ok {
		t.Fatalf("patch = %#v", patchBody)
	}
	if _, err := time.Parse(time.RFC3339, annotation); err != nil {
		t.Fatalf("restart timestamp = %q: %v", annotation, err)
	}
	yamlText, err := c.Get(ctx, "pod", "default", "crash")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(yamlText, "managedFields") || !strings.Contains(yamlText, "nodeName: node-a") {
		t.Fatalf("YAML = %s", yamlText)
	}
}

func TestAge(t *testing.T) {
	now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	for duration, want := range map[time.Duration]string{45 * time.Second: "45s", 12 * time.Minute: "12m", 5 * time.Hour: "5h", 3 * 24 * time.Hour: "3d"} {
		if got := Age(now.Add(-duration), now); got != want {
			t.Errorf("Age(%v) = %q, want %q", duration, got, want)
		}
	}
}

func TestErrors(t *testing.T) {
	_, caPEM, certPEM, keyPEM := clientCertificate(t)
	c, err := New(kubecontext.Spec{Server: "https://127.0.0.1:1", CertificateAuthority: caPEM, ClientCertificate: certPEM, ClientKey: keyPEM})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Pods(t.Context())
	if err == nil || err.Error() != "kubernetes API not reachable at https://127.0.0.1:1" {
		t.Fatalf("unreachable error = %v", err)
	}
}

func clientCertificate(t *testing.T) (*x509.CertPool, []byte, []byte, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<60))
	caTemplate := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "test client CA"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	clientKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	clientSerial, _ := rand.Int(rand.Reader, big.NewInt(1<<60))
	clientTemplate := &x509.Certificate{SerialNumber: clientSerial, Subject: pkix.Name{CommonName: "test client"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	clientDER, err := x509.CreateCertificate(rand.Reader, clientTemplate, ca, &clientKey.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pool, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: clientDER}), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(clientKey)})
}
