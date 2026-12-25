package workflow

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"time"
)

func ValidateOptions(opts Options, body map[string]any) error {
	if opts.Output != "" && (opts.NoWait || opts.NoDownload) {
		return fmt.Errorf("--output cannot be combined with --no-wait or --no-download")
	}
	if opts.Output == "" {
		return nil
	}
	info, err := os.Stat(opts.Output)
	if err == nil {
		if info.IsDir() {
			return nil
		}
		return fmt.Errorf("output already exists: %s", opts.Output)
	}
	if !os.IsNotExist(err) {
		return err
	}
	if count, ok := body["image_count"].(float64); ok && count > 1 {
		return fmt.Errorf("--output must be an existing directory when --count exceeds one")
	}
	parent, err := os.Stat(filepath.Dir(opts.Output))
	if err != nil || !parent.IsDir() {
		return fmt.Errorf("output directory does not exist: %s", filepath.Dir(opts.Output))
	}
	return nil
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var safeExtension = regexp.MustCompile(`^\.[A-Za-z0-9]{1,8}$`)

func (r Runner) Download(ctx context.Context, result Result, output string) (Result, error) {
	if result.Status != "complete" {
		return result, fmt.Errorf("project %s is %s; wait for completion first", result.ID, result.Status)
	}
	if len(result.Outputs) == 0 {
		return result, fmt.Errorf("project %s has no output files", result.ID)
	}
	if !safeID.MatchString(result.ID) {
		return result, fmt.Errorf("project ID cannot be used as a filename")
	}
	dir := "."
	if info, err := os.Stat(output); err == nil && info.IsDir() {
		dir, output = output, ""
	}
	if output != "" && len(result.Outputs) != 1 {
		return result, fmt.Errorf("--output must be an existing directory for multiple files")
	}
	for i := range result.Outputs {
		file := output
		if file == "" {
			u, err := url.Parse(result.Outputs[i].URL)
			if err != nil {
				return result, fmt.Errorf("invalid output URL")
			}
			ext := path.Ext(u.Path)
			if !safeExtension.MatchString(ext) {
				ext = ".bin"
			}
			file = filepath.Join(dir, fmt.Sprintf("mh-%s-%d%s", result.ID, i+1, ext))
		}
		if err := r.save(ctx, result.Outputs[i].URL, file); err != nil {
			hint := fmt.Sprintf("the project is finished, so do not create it again. Get it with mh %s download %s", result.Type, result.ID)
			if i > 0 {
				hint += " --output FOLDER, using an existing folder without the files already saved"
			}
			return result, fmt.Errorf("download %s: %w; %s", result.ID, err, hint)
		}
		absolute, err := filepath.Abs(file)
		if err != nil {
			return result, err
		}
		result.Outputs[i].Path = absolute
	}
	return result, nil
}

// save tries three times, because the credits are already spent when a download breaks off.
func (r Runner) save(ctx context.Context, address, file string) error {
	for attempt := 1; ; attempt++ {
		f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return fmt.Errorf("create output: %w", err)
		}
		r.note("Downloading " + file)
		err = r.Client.Transfer(ctx, http.MethodGet, address, nil, 0, f)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			return nil
		}
		_ = os.Remove(file)
		if attempt == 3 || ctx.Err() != nil {
			return err
		}
		r.note(fmt.Sprintf("Download failed (%d/3); retrying…", attempt))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(2*attempt) * time.Second):
		}
	}
}
