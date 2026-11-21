package control

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestLaunchAgentPlist(t *testing.T) {
	data, err := launchAgentPlist("/Users/test/Mach & tools/.mach-real", "/Users/test/scratch & state")
	if err != nil {
		t.Fatal(err)
	}
	var document struct{ XMLName xml.Name }
	if err := xml.Unmarshal(data, &document); err != nil || document.XMLName.Local != "plist" {
		t.Fatalf("invalid launchd plist: %v", err)
	}
	for _, expected := range []string{
		"<key>Label</key><string>" + launchdLabel + "</string>",
		"<key>Program</key><string>/Users/test/Mach &amp; tools/.mach-real</string>",
		"<key>ProgramArguments</key><array><string>machd</string></array>",
		"<key>MACH_HOME</key><string>/Users/test/scratch &amp; state</string>",
		"<key>SockPathName</key><string>/Users/test/scratch &amp; state/run/machd.sock</string>",
		"<key>SockPathMode</key><integer>384</integer>",
	} {
		if !strings.Contains(string(data), expected) {
			t.Errorf("plist missing %q", expected)
		}
	}
}
