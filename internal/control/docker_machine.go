package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/m0tay/mach/internal/legacy"
)

var sha256Text = regexp.MustCompile(`^[0-9a-f]{64}$`)

// selectLegacyDockerMachine selects existing protected Docker infrastructure
// without creating or changing it. mach-system supersedes the older
// mach-docker name, but either name must identify one unambiguous descriptor.
func selectLegacyDockerMachine(root string, machines []legacy.Machine) (legacy.Machine, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return legacy.Machine{}, fmt.Errorf("resolve controller state root: %w", err)
	}
	byName := map[string][]legacy.Machine{}
	for _, machine := range machines {
		name := strings.ToLower(machine.Config.Name)
		if name != "mach-system" && name != "mach-docker" {
			continue
		}
		byName[name] = append(byName[name], machine)
	}
	for _, name := range []string{"mach-system", "mach-docker"} {
		if len(byName[name]) > 1 {
			return legacy.Machine{}, fmt.Errorf("multiple legacy Docker infrastructure descriptors named %s", name)
		}
	}
	for _, name := range []string{"mach-system", "mach-docker"} {
		matches := byName[name]
		if len(matches) == 0 {
			continue
		}
		machine := matches[0]
		if machine.ID == "" {
			return legacy.Machine{}, errors.New("legacy Docker infrastructure has no machine ID")
		}
		idMatches := 0
		for _, descriptor := range machines {
			if descriptor.ID == machine.ID {
				idMatches++
			}
		}
		if idMatches != 1 {
			return legacy.Machine{}, fmt.Errorf("legacy Docker infrastructure ID %q is duplicated", machine.ID)
		}
		info, err := os.Lstat(machine.Directory)
		if err != nil {
			return legacy.Machine{}, fmt.Errorf("inspect legacy Docker infrastructure directory: %w", err)
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return legacy.Machine{}, errors.New("legacy Docker infrastructure directory must be a real directory")
		}
		for current := machine.Directory; ; current = filepath.Dir(current) {
			info, err := os.Lstat(current)
			if err != nil {
				return legacy.Machine{}, fmt.Errorf("inspect legacy Docker infrastructure directory ancestry: %w", err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return legacy.Machine{}, errors.New("legacy Docker infrastructure directory has a symlinked ancestor")
			}
			resolved, err := filepath.EvalSymlinks(current)
			if err != nil {
				return legacy.Machine{}, fmt.Errorf("resolve legacy Docker infrastructure directory ancestry: %w", err)
			}
			if resolved == root {
				break
			}
			parent := filepath.Dir(current)
			if parent == current {
				return legacy.Machine{}, errors.New("legacy Docker infrastructure directory escapes the controller state root")
			}
		}
		directory, err := filepath.EvalSymlinks(machine.Directory)
		if err != nil {
			return legacy.Machine{}, fmt.Errorf("resolve legacy Docker infrastructure directory: %w", err)
		}
		relative, err := filepath.Rel(root, directory)
		if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			return legacy.Machine{}, errors.New("legacy Docker infrastructure directory escapes the controller state root")
		}
		if err := verifyDockerImportProvenance(root, machine); err != nil {
			if provisionErr := verifyEngineProvision(machine); provisionErr != nil {
				return legacy.Machine{}, err
			}
		}
		return machine, nil
	}
	return legacy.Machine{}, os.ErrNotExist
}

// verifyDockerImportProvenance is the read-side contract for the explicit
// Docker import operation. The digest records the copied disk at import time;
// it is not recomputed after the guest has legitimately modified that disk.
func verifyDockerImportProvenance(root string, machine legacy.Machine) error {
	data, mode, err := readRegular(filepath.Join(machine.Directory, dockerImportProvenanceFile))
	if err != nil {
		return fmt.Errorf("read Go Docker import provenance: %w", err)
	}
	if mode.Perm()&0o077 != 0 {
		return errors.New("Go Docker import provenance must not be accessible to other users")
	}
	var marker dockerImportProvenance
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&marker); err != nil {
		return fmt.Errorf("parse Go Docker import provenance: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("parse Go Docker import provenance: trailing data")
	}
	source := filepath.Clean(marker.SourceCanonicalPath)
	if _, err := os.Lstat(source); err == nil {
		resolved, resolveErr := filepath.EvalSymlinks(source)
		if resolveErr != nil || resolved != source || pathsOverlap(root, resolved) {
			return errors.New("Go Docker import provenance source is not canonical or external")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New("Go Docker import provenance source cannot be inspected")
	}
	if marker.Schema != 1 || marker.DestinationID != machine.ID || !filepath.IsAbs(source) || source != marker.SourceCanonicalPath || pathsOverlap(root, source) ||
		(marker.SourceDescriptorName != "machine.yaml" && marker.SourceDescriptorName != "machine.json") ||
		!sha256Text.MatchString(marker.SourceDescriptorSHA256) || !sha256Text.MatchString(marker.SourceDiskSHA256) ||
		!sha256Text.MatchString(marker.DestinationDiskSHA256) || marker.SourceDiskSHA256 != marker.DestinationDiskSHA256 {
		return errors.New("Go Docker import provenance does not match the selected machine")
	}
	managedID, managedMode, err := readRegular(filepath.Join(machine.Directory, managedDiskMarker))
	if err != nil || managedMode.Perm()&0o077 != 0 || string(managedID) != machine.ID {
		return errors.New("Go Docker import managed-disk identity does not match the selected machine")
	}
	return nil
}

func validateLegacyDockerDisk(machine legacy.Machine) error {
	disk, err := os.Lstat(filepath.Join(machine.Directory, "disk.raw"))
	if err != nil || !disk.Mode().IsRegular() || disk.Mode()&os.ModeSymlink != 0 || disk.Size() == 0 || disk.Size()%512 != 0 {
		return errors.New("legacy Docker infrastructure disk must be a nonempty aligned regular file")
	}
	return nil
}
