# U9: small packages to ≥ 95 %

**Owns:** new `*_cov_test.go` files in `internal/logx`, `internal/sshclient`, `internal/kubeapi`, `internal/dockerapi`, `internal/kubecontext`, `internal/fdpass`, `internal/legacy`, `internal/machdns`, `internal/portfwd`, `internal/dockercontext` and `internal/guest` (the non-Linux files only). Seams are allowed in those packages.

Take each package to ≥ 95 %, working from `go tool cover -func`. Error branches matter most:
- malformed input;
- I/O errors (use failing readers and writers, and read-only dirs);
- context cancellation;
- server error codes for the HTTP clients;
- rotation edge cases in `logx`;
- DHCP lease parsing edge cases in `legacy` (`lease=0x…` is an expiry time; see AGENTS.md).
