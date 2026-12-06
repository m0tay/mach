package main

import (
	"bytes"
	"testing"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
)

func TestHumanUnits(t *testing.T) {
	for got, want := range map[string]string{
		humanMiB(2048):                              "2 GiB",
		humanMiB(1536):                              "1.5 GiB",
		humanMiB(512):                               "512 MiB",
		humanGiB(20):                                "20 GiB",
		humanBytes(4194304):                         "4 MiB",
		humanBytes(17179869184):                     "16 GiB",
		humanDuration(42 * time.Second):             "42s",
		humanDuration(125 * time.Second):            "2m5s",
		humanDuration(3*time.Hour + 12*time.Minute): "3h12m",
		humanDuration(52*time.Hour + 3*time.Minute): "2d4h",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestMachineTableAndBlock(t *testing.T) {
	var out bytes.Buffer
	machines := []*api.Machine{
		{Name: "debian", State: "running", Distro: "debian", Cpus: 2, MemoryMib: 2048, DiskGib: 20, IpAddress: "192.168.64.5", DefaultMachine: true},
		{Name: "ubuntu-2", State: "stopped", Distro: "ubuntu", Cpus: 4, MemoryMib: 4096, DiskGib: 40},
	}
	if err := printMachines(&out, machines); err != nil {
		t.Fatal(err)
	}
	want := "NAME       STATE     DISTRO   CPUS   MEMORY   DISK     IP             DEFAULT\n" +
		"debian     running   debian   2      2 GiB    20 GiB   192.168.64.5   yes\n" +
		"ubuntu-2   stopped   ubuntu   4      4 GiB    40 GiB   -              no\n"
	if out.String() != want {
		t.Errorf("table:\n%q\nwant:\n%q", out.String(), want)
	}
	out.Reset()
	if err := block(&out, field{"state", "running"}, field{"skipped", ""}, field{"engine vm", "mach-system"}); err != nil {
		t.Fatal(err)
	}
	if want := "state:     running\nengine vm: mach-system\n"; out.String() != want {
		t.Errorf("block %q, want %q", out.String(), want)
	}
}
