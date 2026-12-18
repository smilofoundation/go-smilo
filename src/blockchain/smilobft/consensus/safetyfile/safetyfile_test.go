package safetyfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteReadRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "safety")
	if data, err := Read(path); data != nil || err != nil {
		t.Fatalf("no file: %q %v", data, err)
	}
	if ok, err := Exists(path); ok || err != nil {
		t.Fatalf("no file: %v %v", ok, err)
	}
	for _, want := range []string{"one", "two"} {
		if err := Write(path, []byte(want)); err != nil {
			t.Fatal(err)
		}
		if data, err := Read(path); err != nil || string(data) != want {
			t.Fatalf("%q %v, want %q", data, err, want)
		}
	}
	// a write which stopped in the middle leaves the temporary file only
	if err := os.WriteFile(path+".tmp", []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, _ := Read(path); string(data) != "two" {
		t.Fatalf("the temporary file was taken for the data: %q", data)
	}
	if ok, err := Exists(path); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	if ok, _ := Exists(path); ok {
		t.Fatal("the file is still there")
	}
	if Remove(path) == nil {
		t.Fatal("removing no file went well")
	}
	if Write(filepath.Join(path, "no", "such"), nil) == nil {
		t.Fatal("a write into a directory which does not exist went well")
	}
}
