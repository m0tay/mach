package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc/metadata"
)

type createProgressTestStream struct {
	ctx     context.Context
	updates []*api.CreateMachineWithProgressResponse
}

func (s *createProgressTestStream) Context() context.Context     { return s.ctx }
func (s *createProgressTestStream) SetHeader(metadata.MD) error  { return nil }
func (s *createProgressTestStream) SendHeader(metadata.MD) error { return nil }
func (s *createProgressTestStream) SetTrailer(metadata.MD)       {}
func (s *createProgressTestStream) SendMsg(any) error            { return nil }
func (s *createProgressTestStream) RecvMsg(any) error            { return nil }
func (s *createProgressTestStream) Send(update *api.CreateMachineWithProgressResponse) error {
	s.updates = append(s.updates, update)
	return nil
}

func TestCreateProgressPreparedImage(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "prepared.raw")
	if err := os.WriteFile(image, make([]byte, 512), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{root: root}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	stream := &createProgressTestStream{ctx: ctx}
	err := s.CreateMachineWithProgress(&api.CreateMachineWithProgressRequest{Request: &api.CreateMachineRequest{
		Name: "progress-local", Image: image,
	}}, stream)
	if err != nil {
		t.Fatal(err)
	}
	if len(stream.updates) != 2 || stream.updates[0].GetProgress().GetPhase() != api.CreateMachinePhase_CREATE_MACHINE_PHASE_PREPARING_DISK {
		t.Fatalf("progress updates = %#v; want preparing disk then result", stream.updates)
	}
	result := stream.updates[1].GetResult()
	if result == nil || result.GetOperation().GetState() != "stopped" || result.GetOperation().GetResource() != "progress-local" {
		t.Fatalf("terminal result = %#v; want stopped progress-local", result)
	}
}

func TestCreateProgressURLDownloadAndByteSample(t *testing.T) {
	root := t.TempDir()
	payload := make([]byte, 512)
	for i := range payload {
		payload[i] = byte(i)
	}
	digest := sha256.Sum256(payload)
	checksum := hex.EncodeToString(digest[:])
	oldDownloader := imageDownloader
	downloadCalls := 0
	imageDownloader = func(ctx context.Context, _ string, dst io.Writer, _ int64) error {
		downloadCalls++
		if _, err := dst.Write(payload[:256]); err != nil {
			return err
		}
		_, err := dst.Write(payload[256:])
		return err
	}
	t.Cleanup(func() { imageDownloader = oldDownloader })
	s := &server{root: root}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	stream := &createProgressTestStream{ctx: ctx}
	err := s.CreateMachineWithProgress(&api.CreateMachineWithProgressRequest{Request: &api.CreateMachineRequest{
		Name: "progress-url", Image: "https://images.example.test/disk.raw", ImageSha256: checksum,
	}}, stream)
	if err != nil {
		t.Fatal(err)
	}
	phases := make([]api.CreateMachinePhase, 0, len(stream.updates))
	var sampled bool
	for _, update := range stream.updates {
		if progress := update.GetProgress(); progress != nil {
			if len(phases) == 0 || phases[len(phases)-1] != progress.GetPhase() {
				phases = append(phases, progress.GetPhase())
			}
			if progress.GetBytesDownloaded() > 0 && progress.GetBytesPerSecond() > 0 {
				sampled = true
			}
		}
	}
	want := []api.CreateMachinePhase{
		api.CreateMachinePhase_CREATE_MACHINE_PHASE_DOWNLOADING,
		api.CreateMachinePhase_CREATE_MACHINE_PHASE_VERIFYING,
		api.CreateMachinePhase_CREATE_MACHINE_PHASE_PREPARING_DISK,
	}
	if !slices.Equal(phases, want) {
		t.Fatalf("phase sequence = %v; want %v", phases, want)
	}
	if !sampled {
		t.Fatalf("no download byte sample in updates: %#v", stream.updates)
	}
	result := stream.updates[len(stream.updates)-1].GetResult()
	if result == nil || result.GetOperation().GetState() != "stopped" || result.GetOperation().GetResource() != "progress-url" {
		t.Fatalf("terminal result = %#v; want stopped progress-url", result)
	}
	if downloadCalls != 1 {
		t.Fatalf("download calls=%d; want one cold download", downloadCalls)
	}

	cached := &createProgressTestStream{ctx: ctx}
	err = s.CreateMachineWithProgress(&api.CreateMachineWithProgressRequest{Request: &api.CreateMachineRequest{
		Name: "progress-url-cached", Image: "https://images.example.test/disk.raw", ImageSha256: checksum,
	}}, cached)
	if err != nil {
		t.Fatal(err)
	}
	cachedPhases := make([]api.CreateMachinePhase, 0, len(cached.updates))
	for _, update := range cached.updates {
		if progress := update.GetProgress(); progress != nil {
			cachedPhases = append(cachedPhases, progress.GetPhase())
		}
	}
	wantCached := []api.CreateMachinePhase{api.CreateMachinePhase_CREATE_MACHINE_PHASE_VERIFYING, api.CreateMachinePhase_CREATE_MACHINE_PHASE_PREPARING_DISK}
	if !slices.Equal(cachedPhases, wantCached) {
		t.Fatalf("cached phases=%v; want %v", cachedPhases, wantCached)
	}
	if downloadCalls != 1 {
		t.Fatalf("cached create redownloaded image; calls=%d", downloadCalls)
	}
}
