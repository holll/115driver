package cmd

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SheltonZhu/115driver/pkg/driver"
)

func TestResolveDownloadTargetPath_UsesExplicitFilePath(t *testing.T) {
	got := resolveDownloadTargetPath(filepath.Join("/tmp", "custom-name.mp4"), "remote-name.mp4")
	want := filepath.Join("/tmp", "custom-name.mp4")
	if got != want {
		t.Fatalf("unexpected target path: got %q want %q", got, want)
	}
}

func TestResolveDownloadTargetPath_AppendsNameForDirectoryHint(t *testing.T) {
	got := resolveDownloadTargetPath("/tmp/downloads/", "remote-name.mp4")
	want := filepath.Join("/tmp/downloads", "remote-name.mp4")
	if got != want {
		t.Fatalf("unexpected target path: got %q want %q", got, want)
	}
}

func TestResolveDownloadTargetPath_TreatsNonExistingExtensionlessPathAsFile(t *testing.T) {
	got := resolveDownloadTargetPath(filepath.Join("/tmp", "LICENSE"), "remote-name.mp4")
	want := filepath.Join("/tmp", "LICENSE")
	if got != want {
		t.Fatalf("unexpected target path: got %q want %q", got, want)
	}
}

func TestDownloadHTTPClientUsesConfiguredTimeout(t *testing.T) {
	client := newDownloadHTTPClient(90 * time.Second)
	if client.Timeout != 90*time.Second {
		t.Fatalf("expected configured timeout, got %s", client.Timeout)
	}
}

func TestDownloadHTTPClientDefaultTimeoutAllowsLargeDownloads(t *testing.T) {
	if defaultDownloadTimeout < time.Hour {
		t.Fatalf("expected default timeout to allow large downloads, got %s", defaultDownloadTimeout)
	}
}

func TestValidateDownloadTimeoutRejectsNegativeTimeout(t *testing.T) {
	if err := validateDownloadTimeout(-time.Second); err == nil {
		t.Fatal("expected negative timeout to be rejected")
	}
}

func TestValidateDownloadTimeoutAllowsZeroToDisableTimeout(t *testing.T) {
	if err := validateDownloadTimeout(0); err != nil {
		t.Fatalf("expected zero timeout to be accepted: %v", err)
	}
}

type stubDirectoryDownloadClient struct {
	entries map[string][]driver.File
	url     string
}

func (c stubDirectoryDownloadClient) List(dirID string, _ ...driver.ListOption) (*[]driver.File, error) {
	entries := c.entries[dirID]
	return &entries, nil
}

func (c stubDirectoryDownloadClient) Download(pickCode string) (*driver.DownloadInfo, error) {
	return &driver.DownloadInfo{
		FileName: "api-name.txt",
		FileSize: driver.StringInt64(len(pickCode)),
		Url:      driver.FileDownloadUrl{Url: c.url + "/" + pickCode},
	}, nil
}

func TestDownloadDirectoryPreservesTree(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, strings.TrimPrefix(r.URL.Path, "/"))
	}))
	defer server.Close()

	c := stubDirectoryDownloadClient{
		url: server.URL,
		entries: map[string][]driver.File{
			"root": {
				{Name: "first.txt", PickCode: "first"},
				{Name: "sub", FileID: "sub", IsDirectory: true},
			},
			"sub": {
				{Name: "second.txt", PickCode: "second"},
				{Name: "empty", FileID: "empty", IsDirectory: true},
			},
		},
	}
	target := filepath.Join(t.TempDir(), "destination")
	for i := 0; i < 2; i++ {
		count, skipped, size, err := downloadDirectory(c, "root", target)
		if err != nil || count != 2 || skipped != 0 || size != 11 {
			t.Fatalf("downloadDirectory: count=%d skipped=%d size=%d err=%v", count, skipped, size, err)
		}
	}
	for name, want := range map[string]string{"first.txt": "first", "sub/second.txt": "second"} {
		got, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("%s: got %q, err=%v, want %q", name, got, err, want)
		}
	}
	if info, err := os.Stat(filepath.Join(target, "sub", "empty")); err != nil || !info.IsDir() {
		t.Fatalf("empty directory not preserved: %v", err)
	}

	c.entries["sub"][0].PickCode = "missing"
	c.entries["sub"][0].Size = 6
	c.entries["sub"][0].Sha1 = "352F7829A2384B001CC12B0C2613C756454A1F6A"
	count, skipped, size, err := downloadDirectory(c, "root", target)
	if err != nil || count != 1 || skipped != 1 || size != 5 {
		t.Fatalf("downloadDirectory: count=%d skipped=%d size=%d err=%v", count, skipped, size, err)
	}

	c.entries["sub"][0].Sha1 = "0000000000000000000000000000000000000000"
	if _, _, _, err := downloadDirectory(c, "root", target); err == nil || !strings.Contains(err.Error(), "second.txt") {
		t.Fatalf("expected error naming the failed file, got %v", err)
	}
	got, err := os.ReadFile(filepath.Join(target, "sub", "second.txt"))
	if err != nil || string(got) != "second" {
		t.Fatalf("failed download modified the existing file: %q, err=%v", got, err)
	}
}

func TestDownloadDirectoryRejectsInvalidEntryName(t *testing.T) {
	c := stubDirectoryDownloadClient{entries: map[string][]driver.File{
		"root": {{Name: "../outside", FileID: "outside", IsDirectory: true}},
	}}
	parent := t.TempDir()
	if _, _, _, err := downloadDirectory(c, "root", filepath.Join(parent, "destination")); err == nil {
		t.Fatal("expected path traversal to be rejected")
	}
	if _, err := os.Lstat(filepath.Join(parent, "outside")); !os.IsNotExist(err) {
		t.Fatalf("outside directory was not left untouched: %v", err)
	}
}

func TestSaveDownloadResponsePreservesExistingFileOnFailure(t *testing.T) {
	target := filepath.Join(t.TempDir(), "target.txt")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveDownloadResponse(target, strings.NewReader("new"), 2); err == nil {
		t.Fatal("expected short write limit to fail")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old" {
		t.Fatalf("expected existing file to be preserved, got %q", string(got))
	}
}
