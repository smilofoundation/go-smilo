package downloader

import "testing"

// go-ethereum 1.10.14 removed fast sync, which was go-smilo's default sync mode: the config files
// which `dumpconfig` wrote (SyncMode = "fast") and the scripts with `--syncmode fast` keep working
// and give snap sync.
func TestFastSyncModeIsStillAccepted(t *testing.T) {
	for text, want := range map[string]SyncMode{"full": FullSync, "snap": SnapSync, "fast": SnapSync, "light": LightSync} {
		var mode SyncMode
		if err := mode.UnmarshalText([]byte(text)); err != nil {
			t.Errorf("%q: %v", text, err)
			continue
		}
		if mode != want {
			t.Errorf("%q: mode %v, want %v", text, mode, want)
		}
	}
	var mode SyncMode
	if err := mode.UnmarshalText([]byte("nonsense")); err == nil {
		t.Error("an unknown mode was accepted")
	}
	// what is written is what upstream's releases read
	text, err := SnapSync.MarshalText()
	if err != nil || string(text) != "snap" {
		t.Errorf("snap marshals as %q, %v", text, err)
	}
}
