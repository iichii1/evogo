package message_service

import (
	"os"
	"testing"
)

func TestPrivateTempFileCleanup(t *testing.T) {
	f, err := newMediaFile("video/mp4")
	if err != nil {
		t.Fatal(err)
	}
	name := f.Name()
	info, err := f.Stat()
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Error("unsafe temporary permissions")
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(name); !os.IsNotExist(err) {
		t.Fatal("temporary file left behind")
	}
}
