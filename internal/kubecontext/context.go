// Package kubecontext manages the kubeconfig context owned by Mach.
package kubecontext

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"
)

const Name = "mach"

var ErrForeign = errors.New("kube context is not owned by Mach")

// Runner executes kubectl CLI arguments without changing the current context.
type Runner interface {
	Run(context.Context, ...string) ([]byte, error)
}

// Spec is the host connection information extracted from K3s's kubeconfig.
type Spec struct {
	Server               string
	CertificateAuthority []byte
	ClientCertificate    []byte
	ClientKey            []byte
}

type k3sConfig struct {
	Clusters []struct {
		Cluster struct {
			CertificateAuthorityData string `yaml:"certificate-authority-data"`
		} `yaml:"cluster"`
	} `yaml:"clusters"`
	Users []struct {
		User struct {
			ClientCertificateData string `yaml:"client-certificate-data"`
			ClientKeyData         string `yaml:"client-key-data"`
		} `yaml:"user"`
	} `yaml:"users"`
}

type kubeconfig struct {
	APIVersion     string         `yaml:"apiVersion"`
	Kind           string         `yaml:"kind"`
	CurrentContext string         `yaml:"current-context"`
	Clusters       []namedCluster `yaml:"clusters"`
	Users          []namedUser    `yaml:"users"`
	Contexts       []namedContext `yaml:"contexts"`
}

type namedCluster struct {
	Name    string `yaml:"name"`
	Cluster struct {
		Server                   string `yaml:"server"`
		CertificateAuthorityData string `yaml:"certificate-authority-data"`
	} `yaml:"cluster"`
}

type namedUser struct {
	Name string `yaml:"name"`
	User struct {
		ClientCertificateData string `yaml:"client-certificate-data"`
		ClientKeyData         string `yaml:"client-key-data"`
	} `yaml:"user"`
}

type namedContext struct {
	Name    string `yaml:"name"`
	Context struct {
		Cluster string `yaml:"cluster"`
		User    string `yaml:"user"`
	} `yaml:"context"`
}

// Build extracts the K3s client credentials and rewrites the API address for
// the host relay.
func Build(k3sYAML []byte, port uint16) (Spec, error) {
	if port == 0 {
		return Spec{}, errors.New("K3s port is required")
	}
	var config k3sConfig
	if err := yaml.Unmarshal(k3sYAML, &config); err != nil {
		return Spec{}, fmt.Errorf("decode K3s kubeconfig: %w", err)
	}
	if len(config.Clusters) != 1 || len(config.Users) != 1 {
		return Spec{}, errors.New("K3s kubeconfig must contain one cluster and one user")
	}
	decode := func(name, value string) ([]byte, error) {
		if value == "" {
			return nil, fmt.Errorf("K3s kubeconfig missing %s", name)
		}
		data, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return nil, fmt.Errorf("decode K3s %s: %w", name, err)
		}
		return data, nil
	}
	ca, err := decode("certificate-authority-data", config.Clusters[0].Cluster.CertificateAuthorityData)
	if err != nil {
		return Spec{}, err
	}
	cert, err := decode("client-certificate-data", config.Users[0].User.ClientCertificateData)
	if err != nil {
		return Spec{}, err
	}
	key, err := decode("client-key-data", config.Users[0].User.ClientKeyData)
	if err != nil {
		return Spec{}, err
	}
	return Spec{Server: fmt.Sprintf("https://127.0.0.1:%d", port), CertificateAuthority: ca, ClientCertificate: cert, ClientKey: key}, nil
}

// Ensure writes Mach's context without selecting it. A context named mach that
// points anywhere else is preserved.
func Ensure(ctx context.Context, runner Runner, spec Spec) error {
	if runner == nil {
		return errors.New("kubectl runner is required")
	}
	if spec.Server == "" || len(spec.CertificateAuthority) == 0 || len(spec.ClientCertificate) == 0 || len(spec.ClientKey) == 0 {
		return errors.New("incomplete kube context")
	}
	data, err := runner.Run(ctx, "config", "view", "-o", "json")
	if err != nil {
		return fmt.Errorf("kubectl config view: %w", err)
	}
	var current struct {
		Contexts []struct {
			Name    string `json:"name"`
			Context struct {
				Cluster string `json:"cluster"`
			} `json:"context"`
		} `json:"contexts"`
		Clusters []struct {
			Name    string `json:"name"`
			Cluster struct {
				Server string `json:"server"`
			} `json:"cluster"`
		} `json:"clusters"`
	}
	if err := json.Unmarshal(data, &current); err != nil {
		return fmt.Errorf("decode kubectl config: %w", err)
	}
	for _, context := range current.Contexts {
		if context.Name != Name {
			continue
		}
		for _, cluster := range current.Clusters {
			if cluster.Name == context.Context.Cluster && cluster.Cluster.Server == spec.Server {
				goto write
			}
		}
		return fmt.Errorf("%w: refuse to replace foreign kube context %q", ErrForeign, Name)
	}

write:
	dir, err := os.MkdirTemp("", "mach-kubecontext-")
	if err != nil {
		return fmt.Errorf("create kube context directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("secure kube context directory: %w", err)
	}
	defer os.RemoveAll(dir)
	write := func(name string, data []byte) (string, error) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return "", err
		}
		return path, nil
	}
	ca, err := write("ca.crt", spec.CertificateAuthority)
	if err != nil {
		return err
	}
	cert, err := write("client.crt", spec.ClientCertificate)
	if err != nil {
		return err
	}
	key, err := write("client.key", spec.ClientKey)
	if err != nil {
		return err
	}
	commands := [][]string{
		{"config", "set-cluster", Name, "--server=" + spec.Server, "--certificate-authority=" + ca, "--embed-certs=true"},
		{"config", "set-credentials", Name, "--client-certificate=" + cert, "--client-key=" + key, "--embed-certs=true"},
		{"config", "set-context", Name, "--cluster=" + Name, "--user=" + Name},
	}
	for _, args := range commands {
		if _, err := runner.Run(ctx, args...); err != nil {
			return fmt.Errorf("kubectl %s: %w", args[1], err)
		}
	}
	return nil
}

// YAML returns Spec as a standalone kubeconfig.
func (s Spec) YAML() ([]byte, error) {
	config := kubeconfig{APIVersion: "v1", Kind: "Config", CurrentContext: Name, Clusters: []namedCluster{{Name: Name}}, Users: []namedUser{{Name: Name}}, Contexts: []namedContext{{Name: Name}}}
	config.Clusters[0].Cluster.Server = s.Server
	config.Clusters[0].Cluster.CertificateAuthorityData = base64.StdEncoding.EncodeToString(s.CertificateAuthority)
	config.Users[0].User.ClientCertificateData = base64.StdEncoding.EncodeToString(s.ClientCertificate)
	config.Users[0].User.ClientKeyData = base64.StdEncoding.EncodeToString(s.ClientKey)
	config.Contexts[0].Context.Cluster = Name
	config.Contexts[0].Context.User = Name
	return yaml.Marshal(config)
}
