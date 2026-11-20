package applecontainer

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestInspectPinnedEngine(t *testing.T) {
	for _, tc := range []struct {
		name, version, status, want string
		clusters                    bool
	}{
		{"running", "1.7.1", "running", "running", true},
		{"stopped", "1.7.1", "not running", "stopped", false},
		{"unregistered", "1.7.1", "unregistered", "stopped", false},
		{"different release", "1.8.0", "", "unverified version", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls [][]string
			snapshot, err := inspectEngine(t.Context(), func(_ context.Context, args ...string) ([]byte, error) {
				calls = append(calls, args)
				switch {
				case slices.Equal(args, []string{"system", "version", "--format", "json"}):
					return []byte(`[{"appName":"container","version":"` + tc.version + `"}]`), nil
				case slices.Equal(args, []string{"system", "status", "--format", "json"}):
					data := []byte(`{"status":"` + tc.status + `"}`)
					if tc.status != "running" {
						return data, errors.New("exit status 1")
					}
					return data, nil
				case tc.clusters && slices.Equal(args, []string{"cluster", "list", "--format", "json"}):
					return []byte(`[{"id":"dev","status":{"state":"degraded","nodes":[]}}]`), nil
				default:
					t.Fatalf("unexpected engine command: %v", args)
					return nil, nil
				}
			}, true)
			if err != nil || snapshot.State != tc.want || snapshot.Compatible != (tc.version == "1.7.1") {
				t.Fatalf("engine snapshot: %+v, %v", snapshot, err)
			}
			if tc.clusters && (len(snapshot.Clusters) != 1 || snapshot.Clusters[0].ID != "dev" || snapshot.Clusters[0].Status.State != "degraded") {
				t.Fatalf("cluster snapshot: %+v", snapshot.Clusters)
			}
			if !snapshot.Compatible && len(calls) != 1 {
				t.Fatalf("unsupported runtime executed commands after version check: %v", calls)
			}
		})
	}
}
