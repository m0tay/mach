package worker

import (
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestCanonicalEntitlementsAuthorizeNativeVMNetworking(t *testing.T) {
	file, err := os.Open(filepath.Join("..", "..", "entitlements-vmnet.plist"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	required := map[string]bool{
		"com.apple.security.hypervisor":     false,
		"com.apple.security.virtualization": false,
		"com.apple.vm.networking":           false,
	}
	decoder := xml.NewDecoder(file)
	var key string
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("parse entitlements.plist: %v", err)
		}
		switch element := token.(type) {
		case xml.StartElement:
			switch element.Name.Local {
			case "key":
				if err := decoder.DecodeElement(&key, &element); err != nil {
					t.Fatalf("parse entitlement key: %v", err)
				}
			case "true":
				if _, ok := required[key]; ok {
					required[key] = true
				}
				key = ""
			default:
				key = ""
			}
		}
	}
	for entitlement, enabled := range required {
		if !enabled {
			t.Errorf("entitlements-vmnet.plist must enable %s", entitlement)
		}
	}
}
