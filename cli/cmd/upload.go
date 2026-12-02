package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/SheltonZhu/115driver/cli/internal/output"
	"github.com/SheltonZhu/115driver/cli/internal/resolver"
	"github.com/SheltonZhu/115driver/pkg/driver"
	"github.com/cheggaaa/pb/v3"
	"github.com/spf13/cobra"
)

var uploadCmd = &cobra.Command{
	Use:   "upload <local_path>... <remote_dir>",
	Short: "Upload files or directories to a remote directory",
	Args:  cobra.MinimumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		// The last argument is the remote directory; all preceding arguments are
		// local sources, so shell globs like `upload AV-Done/* /Emby/AV-cli`
		// upload every matched file directly into the target directory.
		localPaths, remoteDir := splitUploadArgs(args)

		dirID, err := resolver.ResolveDir(client, remoteDir)
		if err != nil {
			return &exitError{code: output.ExitNotFound, msg: fmt.Sprintf("Remote directory not found: %s", remoteDir)}
		}

		deleteAfterUpload, _ := cmd.Flags().GetBool("delete-after-upload")
		var cleanup *uploadCleanup
		if deleteAfterUpload {
			cleanup = &uploadCleanup{}
		}

		var (
			filesUploaded  int
			foldersCreated int
			filesSkipped   int
			errors         []string
		)
		for _, localPath := range localPaths {
			stat, statPath := os.Stat, localPath
			if cleanup != nil {
				stat = os.Lstat
				// 避免尾随分隔符让 Lstat 跟随目录符号链接。
				trimmed := strings.TrimRightFunc(localPath, func(r rune) bool {
					return r == '/' || (r == '\\' && os.IsPathSeparator('\\'))
				})
				if trimmed != filepath.VolumeName(localPath) {
					statPath = trimmed
				}
			}
			info, err := stat(statPath)
			if err != nil {
				if os.IsNotExist(err) {
					errors = append(errors, fmt.Sprintf("local path does not exist: %q", localPath))
				} else {
					errors = append(errors, fmt.Sprintf("cannot access %s: %v", localPath, err))
				}
				continue
			}

			if info.IsDir() {
				summary, uerr := uploadFolder(localPath, dirID, client, cleanup)
				if uerr != nil {
					errors = append(errors, uerr.Error())
					continue
				}
				foldersCreated += summary.foldersCreated
				filesUploaded += summary.filesUploaded
				filesSkipped += summary.skipped
				errors = append(errors, summary.errors...)
				if !jsonOutput {
					fmt.Printf("Folder upload complete: %s -> %s (%d folders, %d files)\n", filepath.Base(localPath), remoteDir, summary.foldersCreated, summary.filesUploaded)
				}
				continue
			}

			if cleanup != nil && !info.Mode().IsRegular() {
				filesSkipped++
				continue
			}
			ok, err := uploadSingleFile(client, localPath, dirID, remoteDir, cleanup)
			if err != nil {
				errors = append(errors, fmt.Sprintf("upload %s: %v", localPath, err))
				continue
			}
			if ok {
				filesUploaded++
			}
		}

		result := map[string]interface{}{
			"remote_dir":      remoteDir,
			"files_uploaded":  filesUploaded,
			"folders_created": foldersCreated,
			"files_skipped":   filesSkipped,
		}
		var cleanupErrors []string
		if cleanup != nil {
			result["files_deleted"] = cleanup.deleted
			cleanupErrors = cleanup.errors
			if len(cleanupErrors) > 0 {
				result["cleanup_errors"] = cleanupErrors
			}
		}
		if len(errors) > 0 || len(cleanupErrors) > 0 {
			if !jsonOutput {
				return &exitError{code: output.ExitError, msg: strings.Join(append(errors, cleanupErrors...), "\n       ")}
			}
			var messages []string
			if len(errors) > 0 {
				result["errors"] = errors
				messages = append(messages, fmt.Sprintf("%d upload error(s)", len(errors)))
			}
			if len(cleanupErrors) > 0 {
				messages = append(messages, fmt.Sprintf("%d local deletion error(s) after successful upload", len(cleanupErrors)))
			}
			return &exitError{code: output.ExitError, msg: strings.Join(messages, "; "), data: result}
		}
		printer.PrintSuccess(result)
		if !jsonOutput {
			fmt.Printf("Upload complete: %d file(s), %d folder(s) -> %s\n", filesUploaded, foldersCreated, remoteDir)
		}
		return nil
	},
}

type singleFileUploadClient interface {
	RapidUploadOrByOSSWithProgress(dirID, fileName string, fileSize int64, r io.ReadSeeker, progress *driver.UploadProgressCallbacks) error
	RapidUploadOrByMultipartWithCallbacks(dirID, fileName string, fileSize int64, r *os.File, progress *driver.UploadMultipartProgressCallbacks, opts ...driver.UploadMultipartOption) error
}

// uploadSingleFile 上传单个文件，并在终端显示 SHA1 和传输进度。
func uploadSingleFile(client singleFileUploadClient, localPath, dirID, remoteDir string, cleanup *uploadCleanup) (uploaded bool, err error) {
	f, err := os.Open(localPath)
	if err != nil {
		return false, fmt.Errorf("cannot open local file: %w", err)
	}
	info, err := f.Stat()
	defer func() { cleanup.finish(f, info, uploaded) }()
	if err != nil {
		return false, fmt.Errorf("cannot stat local file: %w", err)
	}

	size := info.Size()
	fileName := filepath.Base(localPath)

	if !jsonOutput {
		fmt.Printf("Uploading %s (%s)...\n", fileName, output.FormatFileSize(size))
	}

	var hashBar, uploadBar *pb.ProgressBar
	if !jsonOutput {
		hashBar = output.CreateProgressBar(size)
		if hashBar != nil {
			hashBar.SetTemplateString(`{{string . "stage" }} {{counters . }} {{bar . }} {{percent . }} {{speed . "%s/s" "? B/s" }}`)
			hashBar.Set(pb.Bytes, true)
			hashBar.Set("stage", "Computing SHA1")
		}
	}
	progress := &driver.UploadProgressCallbacks{
		Hash: func(n int64) {
			if hashBar != nil {
				hashBar.SetCurrent(n)
			}
		},
		Upload: func(n int64) {
			if hashBar != nil && uploadBar == nil {
				hashBar.Finish()
				hashBar = nil
				uploadBar = output.CreateProgressBar(size)
				if uploadBar != nil {
					uploadBar.SetTemplateString(`{{string . "stage" }} {{counters . }} {{bar . }} {{percent . }} {{speed . "%s/s" "? B/s" }}`)
					uploadBar.Set(pb.Bytes, true)
					uploadBar.Set("stage", "Uploading to 115")
				}
			}
			if uploadBar != nil {
				uploadBar.SetCurrent(n)
			}
		},
	}

	if size >= 5*driver.GB {
		err = client.RapidUploadOrByMultipartWithCallbacks(dirID, fileName, size, f, &driver.UploadMultipartProgressCallbacks{
			Hash: progress.Hash,
			UploadedParts: func(current, total int) {
				if uploadBar == nil {
					progress.Upload(0)
					if uploadBar != nil {
						uploadBar.Set(pb.Bytes, false)
						uploadBar.SetTemplateString(`{{string . "stage" }} {{counters . }} {{bar . }} {{percent . }} {{speed . }}`)
						uploadBar.SetTotal(int64(total))
					}
				}
				if uploadBar != nil {
					uploadBar.SetCurrent(int64(current))
				}
			},
		})
	} else {
		err = client.RapidUploadOrByOSSWithProgress(dirID, fileName, size, f, progress)
	}
	output.FinishProgress(hashBar)
	output.FinishProgress(uploadBar)
	if err != nil {
		return false, fmt.Errorf("upload failed: %w", err)
	}
	if !jsonOutput {
		fmt.Printf("Upload complete: %s -> %s\n", fileName, remoteDir)
	}
	return true, nil
}

func init() {
	uploadCmd.Flags().Bool("delete-after-upload", false, "Delete each local regular file after a successful upload (keeps directories and symlinks)")
	rootCmd.AddCommand(uploadCmd)
}

type uploadCleanup struct {
	deleted int
	errors  []string
}

func (c *uploadCleanup) finish(f *os.File, uploadedInfo os.FileInfo, uploaded bool) {
	err := f.Close()
	if c == nil || !uploaded {
		return
	}

	localPath := f.Name()
	if err == nil {
		var current os.FileInfo
		current, err = os.Lstat(localPath)
		if err == nil {
			if !current.Mode().IsRegular() || !os.SameFile(uploadedInfo, current) ||
				uploadedInfo.Size() != current.Size() || !uploadedInfo.ModTime().Equal(current.ModTime()) {
				err = fmt.Errorf("local file changed during upload")
			} else {
				err = os.Remove(localPath)
			}
		}
	}
	if err != nil {
		c.errors = append(c.errors, fmt.Sprintf("upload succeeded, but could not delete local file %q: %v", localPath, err))
		return
	}
	c.deleted++
	if !jsonOutput {
		fmt.Printf("Deleted local file: %q\n", localPath)
	}
}

// splitUploadArgs separates upload arguments into local sources and the final
// remote directory, e.g. `upload a b c /dest` -> sources [a b c], remote /dest.
func splitUploadArgs(args []string) (localPaths []string, remoteDir string) {
	return args[:len(args)-1], args[len(args)-1]
}

// uploadFolderClient is the subset of Pan115Client operations needed to upload a
// directory tree. It is implemented by *driver.Pan115Client and by fakes in tests.
type uploadFolderClient interface {
	Mkdir(parentID, name string) (string, error)
	RapidUploadOrByMultipart(dirID, fileName string, fileSize int64, r *os.File, opts ...driver.UploadMultipartOption) error
	RapidUploadOrByMultipartWithProgress(dirID, fileName string, fileSize int64, r *os.File, onUploadedParts func(current, total int), opts ...driver.UploadMultipartOption) error
	RapidUploadOrByMultipartWithCallbacks(dirID, fileName string, fileSize int64, r *os.File, progress *driver.UploadMultipartProgressCallbacks, opts ...driver.UploadMultipartOption) error
}

// folderUploadSummary collects the outcome of a recursive folder upload.
type folderUploadSummary struct {
	foldersCreated int
	filesUploaded  int
	skipped        int
	errors         []string
}

// uploadFolder uploads a local directory tree under the remote dirID, creating a
// root folder named after the source directory, mirroring each local subdirectory
// and uploading every regular file. Symlinks are skipped to avoid escaping the
// local filesystem root or creating cycles. Root folder creation failures are
// returned as the error; per-file/per-folder failures are collected in summary.
func uploadFolder(localPath, dirID string, client uploadFolderClient, cleanup *uploadCleanup) (folderUploadSummary, error) {
	var summary folderUploadSummary

	folderName := filepath.Base(localPath)
	newDirID, err := client.Mkdir(dirID, folderName)
	if err != nil {
		return summary, fmt.Errorf("create remote folder %q: %w", folderName, err)
	}

	walkFolder(localPath, newDirID, client, &summary, cleanup)
	return summary, nil
}

func walkFolder(localDir, dirID string, client uploadFolderClient, summary *folderUploadSummary, cleanup *uploadCleanup) {
	entries, err := os.ReadDir(localDir)
	if err != nil {
		summary.errors = append(summary.errors, fmt.Sprintf("read directory %s: %v", localDir, err))
		return
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		childPath := filepath.Join(localDir, entry.Name())
		if entry.IsDir() {
			childID, err := client.Mkdir(dirID, entry.Name())
			if err != nil {
				summary.errors = append(summary.errors, fmt.Sprintf("create remote folder for %s: %v", childPath, err))
				continue
			}
			summary.foldersCreated++
			walkFolder(childPath, childID, client, summary, cleanup)
			continue
		}
		if entry.Type().IsRegular() {
			uploadLocalFile(client, childPath, dirID, summary, &folderUploadProgress{}, cleanup)
			continue
		}
		// socket/FIFO/device entries cannot be uploaded; count them so users
		// know something was skipped rather than silently dropped.
		summary.skipped++
	}
}

// uploadLocalFile opens and uploads a single file into the remote directory,
// recording any failure in summary so the surrounding folder upload continues.
// progress, when non-nil, receives per-file lifecycle events for terminal UX.
func uploadLocalFile(client uploadFolderClient, localPath, dirID string, summary *folderUploadSummary, progress *folderUploadProgress, cleanup *uploadCleanup) {
	f, err := os.Open(localPath)
	if err != nil {
		summary.errors = append(summary.errors, fmt.Sprintf("open %s: %v", localPath, err))
		return
	}
	info, err := f.Stat()
	uploaded := false
	defer func() { cleanup.finish(f, info, uploaded) }()
	if err != nil {
		summary.errors = append(summary.errors, fmt.Sprintf("stat %s: %v", localPath, err))
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		summary.errors = append(summary.errors, fmt.Sprintf("seek %s: %v", localPath, err))
		return
	}

	if progress != nil {
		progress.fileStart(filepath.Base(localPath), info.Size())
	}

	var callbacks *driver.UploadMultipartProgressCallbacks
	if progress != nil {
		callbacks = &driver.UploadMultipartProgressCallbacks{
			Hash:          progress.hash,
			UploadedParts: progress.parts,
		}
	}
	err = client.RapidUploadOrByMultipartWithCallbacks(dirID, info.Name(), info.Size(), f, callbacks)
	progress.fileDone()
	if err != nil {
		summary.errors = append(summary.errors, fmt.Sprintf("upload %s: %v", localPath, err))
		return
	}
	summary.filesUploaded++
	uploaded = true
}

// folderUploadProgress renders lightweight per-file feedback during a folder
// upload: a header line with the file name, a "Computing SHA1" bar while the
// digest is calculated, then a part-based bar while multipart parts are
// transferred. All output is skipped for non-terminals or JSON mode.
type folderUploadProgress struct {
	bar         *pb.ProgressBar
	termChecked bool
	isTerm      bool
}

func (p *folderUploadProgress) fileStart(name string, size int64) {
	p.fileDone()
	if jsonOutput || !p.terminal() {
		return
	}
	fmt.Printf("Uploading %s...\n", name)
	if p.bar == nil && size > 0 {
		p.bar = output.CreateProgressBar(size)
		if p.bar != nil {
			p.bar.SetTemplateString(`{{string . "stage" }} {{counters . }} {{bar . }} {{percent . }} {{speed . "%s/s" "? B/s" }}`)
			p.bar.Set(pb.Bytes, true)
			p.bar.Set("stage", "Computing SHA1")
		}
	}
}

// hash advances the SHA1 digest progress bar (bytes hashed so far).
func (p *folderUploadProgress) hash(n int64) {
	if p.bar == nil || jsonOutput || !p.terminal() {
		return
	}
	p.bar.SetCurrent(n)
}

// parts switches from the SHA1 bar to the transfer progress bar (parts
// uploaded out of total) and advances it. Off a terminal CreateProgressBar
// returns nil and calls are no-ops.
func (p *folderUploadProgress) parts(current, total int) {
	if jsonOutput || !p.terminal() {
		return
	}
	if p.bar != nil && p.bar.Get("stage") != "Uploading to 115" {
		p.bar.Finish()
		p.bar = nil
	}
	if p.bar == nil {
		p.bar = output.CreateProgressBar(int64(total))
		if p.bar == nil {
			return
		}
		p.bar.SetTemplateString(`{{string . "stage" }} {{counters . }} {{bar . }} {{percent . }} {{speed . }}`)
		p.bar.Set("stage", "Uploading to 115")
	}
	p.bar.SetCurrent(int64(current))
}

// terminal reports whether stdout is a TTY. It is evaluated lazily so piping
// output (e.g. into a log file) keeps the folder upload quiet.
func (p *folderUploadProgress) terminal() bool {
	if p.termChecked {
		return p.isTerm
	}
	p.termChecked = true
	p.isTerm = output.IsTerminal()
	return p.isTerm
}

// fileDone finalizes any active progress bar.
func (p *folderUploadProgress) fileDone() {
	if p.bar != nil {
		p.bar.Finish()
		p.bar = nil
	}
}
