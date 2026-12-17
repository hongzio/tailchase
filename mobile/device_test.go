package mobile

import (
	"strings"
	"testing"
)

func TestSuggestDeviceName(t *testing.T) {
	for _, tt := range []struct{ deviceName, model, want string }{
		{"Hong's Galaxy S24", "SM-S921N", "hongs-galaxy-s24"},
		{"", "Pixel 9 Pro", "pixel-9-pro"},
		{"홍길동의 휴대폰", "SM-S921N", "sm-s921n"},
		{"", "", "android"},
	} {
		if got := SuggestDeviceName(tt.deviceName, tt.model); got != tt.want {
			t.Errorf("SuggestDeviceName(%q, %q) = %q, want %q", tt.deviceName, tt.model, got, tt.want)
		}
	}
}

func TestManagerDeviceName(t *testing.T) {
	m, err := OpenManager(t.TempDir(), "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Execute(`["device","name","galaxy-s24"]`); err != nil {
		t.Fatal(err)
	}
	snapshot, err := m.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if want := `"device_name":"galaxy-s24"`; !strings.Contains(snapshot, want) {
		t.Fatalf("snapshot %s lacks %s", snapshot, want)
	}
}
