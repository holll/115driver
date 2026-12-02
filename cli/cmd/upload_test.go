package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/cheggaaa/pb/v3"
)

type cliMkdirCall struct{ parentID, name string }

type cliUploadCall struct {
	dirID, fileName string
	size            int64
}

type fakeCLIUploadClient struct {
	nextID      int
	mkdirCalls  []cliMkdirCall
	uploadCalls []cliUploadCall
	failUploads map[string]bool
	failRoot    bool
	onUpload    func(string)
}

func (f *fakeCLIUploadClient) Mkdir(parentID, name string) (string, error) {
	if f.failRoot {
		return "", errors.New("injected root mkdir failure")
	}
	f.nextID++
	id := fmt.Sprintf("d%d", f.nextID)
	f.mkdirCalls = append(f.mkdirCalls, cliMkdirCall{parentID, name})
	return id, nil
}

func (f *fakeCLIUploadClient) RapidUploadOrByMultipart(dirID, fileName string, fileSize int64, r *os.File, opts ...driver.UploadMultipartOption) error {
	return f.RapidUploadOrByMultipartWithProgress(dirID, fileName, fileSize, r, nil, opts...)
}

func (f *fakeCLIUploadClient) RapidUploadOrByMultipartWithProgress(dirID, fileName string, fileSize int64, r *os.File, onUploadedParts func(current, total int), opts ...driver.UploadMultipartOption) error {
	return f.RapidUploadOrByMultipartWithCallbacks(dirID, fileName, fileSize, r, &driver.UploadMultipartProgressCallbacks{UploadedParts: onUploadedParts}, opts...)
}

func (f *fakeCLIUploadClient) RapidUploadOrByMultipartWithCallbacks(dirID, fileName string, fileSize int64, r *os.File, progress *driver.UploadMultipartProgressCallbacks, opts ...driver.UploadMultipartOption) error {
	return f.RapidUploadOrByOSSWithProgress(dirID, fileName, fileSize, r, nil)
}

func (f *fakeCLIUploadClient) RapidUploadOrByOSSWithProgress(dirID, fileName string, fileSize int64, _ io.ReadSeeker, _ *driver.UploadProgressCallbacks) error {
	f.uploadCalls = append(f.uploadCalls, cliUploadCall{dirID, fileName, fileSize})
	if f.onUpload != nil {
		f.onUpload(fileName)
	}
	if f.failUploads[fileName] {
		return errors.New("injected upload failure")
	}
	return nil
}

func writeCLITestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCLIUploadFolderCreatesRemoteRootAndWalksTree(t *testing.T) {
	root := t.TempDir()
	writeCLITestFile(t, filepath.Join(root, "a.txt"), "a")
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(filepath.Join(sub, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCLITestFile(t, filepath.Join(sub, "b.txt"), "b")

	fake := &fakeCLIUploadClient{}
	summary, err := uploadFolder(root, "0", fake, nil)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if len(fake.mkdirCalls) != 3 {
		t.Fatalf("expected 3 mkdir calls (root+sub+empty), got %d: %+v", len(fake.mkdirCalls), fake.mkdirCalls)
	}
	if fake.mkdirCalls[0].parentID != "0" || fake.mkdirCalls[0].name != filepath.Base(root) {
		t.Fatalf("unexpected root mkdir: %+v", fake.mkdirCalls[0])
	}
	if fake.mkdirCalls[1] != (cliMkdirCall{"d1", "sub"}) {
		t.Fatalf("unexpected second mkdir: %+v", fake.mkdirCalls[1])
	}
	if fake.mkdirCalls[2] != (cliMkdirCall{"d2", "empty"}) {
		t.Fatalf("unexpected third mkdir: %+v", fake.mkdirCalls[2])
	}

	if len(fake.uploadCalls) != 2 {
		t.Fatalf("expected 2 upload calls, got %d: %+v", len(fake.uploadCalls), fake.uploadCalls)
	}
	if fake.uploadCalls[0].dirID != "d1" || fake.uploadCalls[0].fileName != "a.txt" {
		t.Fatalf("unexpected first upload: %+v", fake.uploadCalls[0])
	}
	if fake.uploadCalls[1].dirID != "d2" || fake.uploadCalls[1].fileName != "b.txt" {
		t.Fatalf("unexpected second upload: %+v", fake.uploadCalls[1])
	}

	if summary.foldersCreated != 2 || summary.filesUploaded != 2 {
		t.Fatalf("unexpected summary: folders=%d files=%d", summary.foldersCreated, summary.filesUploaded)
	}
	if len(summary.errors) != 0 {
		t.Fatalf("expected no errors, got %v", summary.errors)
	}
}

func TestCLIUploadFolderContinuesAfterFileError(t *testing.T) {
	root := t.TempDir()
	writeCLITestFile(t, filepath.Join(root, "ok.txt"), "ok")
	writeCLITestFile(t, filepath.Join(root, "bad.txt"), "bad")

	fake := &fakeCLIUploadClient{failUploads: map[string]bool{"bad.txt": true}}
	summary, err := uploadFolder(root, "0", fake, nil)
	if err != nil {
		t.Fatalf("expected no root error, got %v", err)
	}

	if len(fake.uploadCalls) != 2 {
		t.Fatalf("expected both files attempted, got %d", len(fake.uploadCalls))
	}
	if summary.filesUploaded != 1 {
		t.Fatalf("expected 1 successful upload, got %d", summary.filesUploaded)
	}
	if len(summary.errors) != 1 {
		t.Fatalf("expected 1 error, got %v", summary.errors)
	}
}

func TestCLIUploadFolderSkipsSymlinks(t *testing.T) {
	root := t.TempDir()
	writeCLITestFile(t, filepath.Join(root, "real.txt"), "real")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeCLITestFile(t, outside, "outside")
	if err := os.Symlink(outside, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlink not supported on this platform: %v", err)
	}

	fake := &fakeCLIUploadClient{}
	cleanup := &uploadCleanup{}
	summary, err := uploadFolder(root, "0", fake, cleanup)
	if err != nil {
		t.Fatalf("expected no root error, got %v", err)
	}

	if len(fake.uploadCalls) != 1 || fake.uploadCalls[0].fileName != "real.txt" {
		t.Fatalf("expected symlink to be skipped, got %+v", fake.uploadCalls)
	}
	if summary.filesUploaded != 1 || cleanup.deleted != 1 || len(cleanup.errors) != 0 {
		t.Fatalf("expected 1 uploaded and deleted file, got upload=%+v, cleanup=%+v", summary, cleanup)
	}
	if target, err := os.Readlink(filepath.Join(root, "link.txt")); err != nil || target != outside {
		t.Errorf("expected symlink to be preserved, got target=%q, err=%v", target, err)
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "outside" {
		t.Errorf("expected symlink target to be preserved, got %q, err=%v", got, err)
	}
}

func TestUploadDeletesOnlyConfirmedFiles(t *testing.T) {
	for _, tt := range []struct {
		name    string
		enabled bool
		fails   bool
		deleted bool
	}{
		{name: "disabled"},
		{name: "success", enabled: true, deleted: true},
		{name: "failure", enabled: true, fails: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			localPath := filepath.Join(t.TempDir(), "file.txt")
			writeCLITestFile(t, localPath, "content")
			fake := &fakeCLIUploadClient{failUploads: map[string]bool{"file.txt": tt.fails}}
			var cleanup *uploadCleanup
			if tt.enabled {
				cleanup = &uploadCleanup{}
			}
			ok, err := uploadSingleFile(fake, localPath, "0", "/", cleanup)
			if ok == tt.fails || (err != nil) != tt.fails {
				t.Fatalf("uploaded=%v, err=%v", ok, err)
			}
			_, err = os.Stat(localPath)
			if tt.deleted && !os.IsNotExist(err) || !tt.deleted && err != nil {
				t.Fatalf("want deleted=%v, stat error=%v", tt.deleted, err)
			}
			if tt.enabled && (len(cleanup.errors) != 0 || (cleanup.deleted == 1) != tt.deleted) {
				t.Fatalf("unexpected cleanup: %+v", cleanup)
			}
		})
	}
}

func TestUploadFolderDeletesEachSuccessBeforeUploadingNextFile(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(root, "a.txt"), filepath.Join(sub, "b.txt")
	writeCLITestFile(t, first, "a")
	writeCLITestFile(t, second, "b")
	fake := &fakeCLIUploadClient{
		failUploads: map[string]bool{"b.txt": true},
		onUpload: func(name string) {
			if name == "b.txt" {
				if _, err := os.Stat(first); !os.IsNotExist(err) {
					t.Fatalf("first file should already be deleted: %v", err)
				}
			}
		},
	}
	cleanup := &uploadCleanup{}
	summary, err := uploadFolder(root, "0", fake, cleanup)
	if err != nil || summary.filesUploaded != 1 || len(summary.errors) != 1 || cleanup.deleted != 1 || len(cleanup.errors) != 0 {
		t.Fatalf("upload=%+v, cleanup=%+v, err=%v", summary, cleanup, err)
	}
	for _, path := range []string{root, sub, second} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("path should be kept: %v", err)
		}
	}
}

func TestUploadPreservesFileChangedDuringUpload(t *testing.T) {
	localPath := filepath.Join(t.TempDir(), "changed.txt")
	writeCLITestFile(t, localPath, "old")
	fake := &fakeCLIUploadClient{onUpload: func(string) {
		writeCLITestFile(t, localPath, "updated content")
	}}
	cleanup := &uploadCleanup{}
	ok, err := uploadSingleFile(fake, localPath, "0", "/", cleanup)
	if !ok || err != nil || cleanup.deleted != 0 || len(cleanup.errors) != 1 {
		t.Fatalf("uploaded=%v, cleanup=%+v, err=%v", ok, cleanup, err)
	}
	if !strings.Contains(cleanup.errors[0], "local file changed during upload") {
		t.Errorf("unexpected cleanup error: %s", cleanup.errors[0])
	}
	if got, err := os.ReadFile(localPath); err != nil || string(got) != "updated content" {
		t.Errorf("updated file must be kept, got %q, err=%v", got, err)
	}
}

func TestSplitUploadArgsSeparatesSourcesAndRemoteDir(t *testing.T) {
	sources, remote := splitUploadArgs([]string{"a.txt", "b.mp4", "/dest/dir"})
	if len(sources) != 2 || sources[0] != "a.txt" || sources[1] != "b.mp4" {
		t.Fatalf("unexpected sources: %v", sources)
	}
	if remote != "/dest/dir" {
		t.Fatalf("unexpected remote dir: %q", remote)
	}
}

func TestSplitUploadArgsSingleSource(t *testing.T) {
	sources, remote := splitUploadArgs([]string{"single.mp4", "/dest"})
	if len(sources) != 1 || sources[0] != "single.mp4" {
		t.Fatalf("unexpected sources: %v", sources)
	}
	if remote != "/dest" {
		t.Fatalf("unexpected remote dir: %q", remote)
	}
}

func TestFolderUploadProgressFormatsBytesButCountsParts(t *testing.T) {
	previousJSON, previousStdout := jsonOutput, os.Stdout
	sink, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	jsonOutput, os.Stdout = false, sink
	t.Cleanup(func() {
		jsonOutput, os.Stdout = previousJSON, previousStdout
		sink.Close()
	})

	progress := &folderUploadProgress{termChecked: true, isTerm: true}
	t.Cleanup(progress.fileDone)
	progress.fileStart("large.bin", 9754295947)
	if progress.bar == nil {
		t.Fatal("expected hash progress bar")
	}
	progress.hash(5218598912)
	if !progress.bar.GetBool(pb.Bytes) {
		t.Fatal("hash progress must use byte units")
	}
	rendered := progress.bar.String()
	if !strings.Contains(rendered, "4.86 GiB / 9.08 GiB") || !strings.Contains(rendered, "B/s") {
		t.Fatalf("expected readable capacity and byte speed, got %q", rendered)
	}

	progress.parts(3, 10)
	if progress.bar == nil || progress.bar.GetBool(pb.Bytes) {
		t.Fatal("multipart progress must count parts, not bytes")
	}
	if rendered := progress.bar.String(); !strings.Contains(rendered, "3 / 10") {
		t.Fatalf("expected part counters, got %q", rendered)
	}
}

func TestFolderUploadProgressReusesTransferBar(t *testing.T) {
	previousJSON := jsonOutput
	jsonOutput = false
	t.Cleanup(func() { jsonOutput = previousJSON })

	bar := pb.New64(10)
	bar.Set("stage", "Uploading to 115")
	progress := &folderUploadProgress{bar: bar, termChecked: true, isTerm: true}
	t.Cleanup(progress.fileDone)

	for _, current := range []int{1, 2, 5, 10} {
		progress.parts(current, 10)
		if progress.bar != bar {
			t.Fatal("transfer updates must reuse the existing progress bar")
		}
		if got := bar.Current(); got != int64(current) {
			t.Fatalf("progress=%d, want %d", got, current)
		}
	}
}

func TestCLIUploadFolderRootMkdirFailureReturnsError(t *testing.T) {
	root := t.TempDir()
	writeCLITestFile(t, filepath.Join(root, "a.txt"), "a")

	fake := &fakeCLIUploadClient{failRoot: true}
	if _, err := uploadFolder(root, "0", fake, nil); err == nil {
		t.Fatal("expected error from failed root mkdir")
	}
	if len(fake.uploadCalls) != 0 {
		t.Fatalf("expected no uploads after root mkdir failure, got %+v", fake.uploadCalls)
	}
}
