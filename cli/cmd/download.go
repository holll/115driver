package cmd

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cheggaaa/pb/v3"
	"github.com/holll/115driver/cli/internal/output"
	"github.com/holll/115driver/cli/internal/resolver"
	"github.com/holll/115driver/pkg/driver"
	"github.com/spf13/cobra"
)

const defaultDownloadTimeout = 2 * time.Hour

var downloadTimeout = defaultDownloadTimeout

var downloadCmd = &cobra.Command{
	Use:   "download <remote_path> <local_path>",
	Short: "Download a remote file or directory",
	Args:  cobra.ExactArgs(2),
	Long: "Download a remote file or recursively download a directory. For a directory, local_path is the destination root.\n" +
		"Existing files are skipped only if their size and SHA1 match remote metadata.",
	RunE: func(cmd *cobra.Command, args []string) error {
		remotePath := args[0]
		localTarget := args[1]
		if err := validateDownloadTimeout(downloadTimeout); err != nil {
			return &exitError{code: output.ExitArgs, msg: err.Error()}
		}

		fileID, isDir, err := resolver.ResolvePath(client, remotePath)
		if err != nil {
			return &exitError{code: output.ExitNotFound, msg: err.Error()}
		}

		if isDir {
			localPath := filepath.Clean(localTarget)
			count, skipped, size, err := downloadDirectory(client, fileID, localPath)
			if err != nil {
				return &exitError{code: output.ExitError, msg: fmt.Sprintf("Directory download failed: %v", err)}
			}
			printer.PrintSuccess(map[string]interface{}{
				"remote_path":   remotePath,
				"local_path":    localPath,
				"file_count":    count,
				"skipped_count": skipped,
				"size":          size,
			})
			if !jsonOutput {
				fmt.Printf("Download complete: %s (%d downloaded, %d skipped)\n", localPath, count, skipped)
			}
			return nil
		}

		fileInfo, err := client.GetFile(fileID)
		if err != nil {
			return &exitError{code: output.ExitError, msg: err.Error()}
		}

		dlInfo, err := client.Download(fileInfo.PickCode)
		if err != nil {
			return &exitError{code: output.ExitError, msg: fmt.Sprintf("Failed to get download URL: %v", err)}
		}

		localPath := resolver.ResolveLocalDownloadPath(localTarget, dlInfo.FileName)

		skipped := skipVerifiedDownload(localPath, fileInfo.Size, fileInfo.Sha1)
		if !skipped {
			if err := transferDownload(dlInfo, localPath); err != nil {
				return &exitError{code: output.ExitError, msg: fmt.Sprintf("Download failed: %v", err)}
			}
		}

		printer.PrintSuccess(map[string]interface{}{
			"remote_path": remotePath,
			"local_path":  localPath,
			"size":        int64(dlInfo.FileSize),
			"skipped":     skipped,
		})
		if !jsonOutput && !skipped {
			fmt.Printf("Download complete: %s\n", localPath)
		}
		return nil
	},
}

type directoryDownloadClient interface {
	List(dirID string, opts ...driver.ListOption) (*[]driver.File, error)
	Download(pickCode string) (*driver.DownloadInfo, error)
}

func downloadDirectory(c directoryDownloadClient, dirID, localDir string) (count, skipped int, size int64, err error) {
	info, err := os.Lstat(localDir)
	if os.IsNotExist(err) {
		err = os.MkdirAll(localDir, 0755)
	} else if err == nil && !info.IsDir() {
		err = fmt.Errorf("destination is not a directory")
	}
	if err != nil {
		return 0, 0, 0, fmt.Errorf("%s: %w", localDir, err)
	}

	entries, err := c.List(dirID)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("list directory for %s: %w", localDir, err)
	}
	for _, entry := range *entries {
		name := entry.Name
		if name == "." || !filepath.IsLocal(name) || filepath.Base(name) != name ||
			(os.PathSeparator == '\\' && (strings.Contains(name, ":") || strings.TrimRight(name, " .") != name)) {
			return 0, 0, 0, fmt.Errorf("invalid entry name %q in %s", name, localDir)
		}
		localPath := filepath.Join(localDir, name)
		if entry.IsDirectory {
			childCount, childSkipped, childSize, err := downloadDirectory(c, entry.FileID, localPath)
			if err != nil {
				return 0, 0, 0, err
			}
			count += childCount
			skipped += childSkipped
			size += childSize
			continue
		}
		if skipVerifiedDownload(localPath, entry.Size, entry.Sha1) {
			skipped++
			continue
		}
		dlInfo, err := c.Download(entry.PickCode)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("get download URL for %s: %w", localPath, err)
		}
		if err := transferDownload(dlInfo, localPath); err != nil {
			return 0, 0, 0, fmt.Errorf("%s: %w", localPath, err)
		}
		count++
		size += int64(dlInfo.FileSize)
	}
	return count, skipped, size, nil
}

func skipVerifiedDownload(localPath string, size int64, sha string) bool {
	if len(sha) != sha1.Size*2 {
		return false
	}
	want, err := hex.DecodeString(sha)
	if err != nil {
		return false
	}
	info, err := os.Lstat(localPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return false
	}
	f, err := os.Open(localPath)
	if err != nil {
		return false
	}
	defer f.Close()
	hash := sha1.New()
	n, err := io.Copy(hash, f)
	if err != nil || n != size || !bytes.Equal(hash.Sum(nil), want) {
		return false
	}
	if !jsonOutput {
		fmt.Printf("Skipping %s (SHA1 matches)\n", localPath)
	}
	return true
}

func transferDownload(dlInfo *driver.DownloadInfo, localPath string) error {
	if !jsonOutput {
		fmt.Printf("Downloading %s (%s)...\n", dlInfo.FileName, output.FormatFileSize(int64(dlInfo.FileSize)))
	}
	return downloadFile(dlInfo, localPath)
}

func downloadFile(dlInfo *driver.DownloadInfo, localPath string) error {
	if err := os.MkdirAll(filepath.Dir(localPath), 0755); err != nil {
		return err
	}

	req, err := http.NewRequest("GET", dlInfo.Url.Url, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	for k, vals := range dlInfo.Header {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}

	hc := newDownloadHTTPClient(downloadTimeout)
	hc.Transport = dlInfo.HTTPClient().Transport
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("download request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}

	var body io.Reader = resp.Body
	if !jsonOutput {
		total := resp.ContentLength
		if total < 0 {
			total = int64(dlInfo.FileSize)
		}
		if bar := output.CreateProgressBar(total); bar != nil {
			defer bar.Finish()
			bar.Set(pb.Bytes, true)
			if total > 0 {
				bar.SetTemplateString(`{{counters . }} {{bar . }} {{percent . }} {{speed . "%s/s" "? B/s" }}`)
			} else {
				bar.SetTemplateString(`{{counters . }} {{speed . "%s/s" "? B/s" }}`)
			}
			body = bar.NewProxyReader(body)
		}
	}
	return saveDownloadResponse(localPath, body, 0)
}

func resolveDownloadTargetPath(localTarget, fileName string) string {
	return resolver.ResolveLocalDownloadPath(localTarget, fileName)
}

func newDownloadHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}

func validateDownloadTimeout(timeout time.Duration) error {
	if timeout < 0 {
		return fmt.Errorf("timeout must be >= 0")
	}
	return nil
}

func saveDownloadResponse(localPath string, body io.Reader, maxBytes int64) error {
	if err := os.MkdirAll(filepath.Dir(localPath), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(localPath), "."+filepath.Base(localPath)+".*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	var copyErr error
	if maxBytes > 0 {
		limited := &io.LimitedReader{R: body, N: maxBytes + 1}
		written, err := io.Copy(tmp, limited)
		if err != nil {
			copyErr = err
		} else if written > maxBytes || limited.N == 0 {
			copyErr = fmt.Errorf("download exceeds limit of %d bytes", maxBytes)
		}
	} else {
		_, copyErr = io.Copy(tmp, body)
	}
	if copyErr != nil {
		tmp.Close()
		return copyErr
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, localPath)
}

func init() {
	downloadCmd.Flags().DurationVar(&downloadTimeout, "timeout", defaultDownloadTimeout, "Download timeout, use 0 to disable")
	rootCmd.AddCommand(downloadCmd)
}
