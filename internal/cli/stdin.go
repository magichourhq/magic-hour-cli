package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/magichourhq/magic-hour-cli/internal/catalog"
	"github.com/magichourhq/magic-hour-cli/internal/workflow"
)

// resolveStdin only reads a stream when a file flag explicitly contains '-'.
func resolveStdin(ctx context.Context, input io.Reader, op catalog.Operation, values map[string][]string) error {
	var field *catalog.Field
	for i, f := range op.Fields {
		if f.FileKind == "" {
			continue
		}
		for _, value := range values[f.Flag] {
			if value != "-" {
				continue
			}
			if field != nil {
				return fmt.Errorf("only one file input may read stdin")
			}
			field = &op.Fields[i]
		}
	}
	if field == nil {
		return nil
	}
	data, err := readInput(ctx, input, 4<<20)
	if err != nil {
		return err
	}
	var result workflow.Result
	if err := json.Unmarshal(data, &result); err != nil {
		return fmt.Errorf("--%s - expects mh JSON output on stdin", field.Flag)
	}
	if result.Status != "complete" {
		return fmt.Errorf("stdin project is not complete (status %q)", result.Status)
	}
	if result.Error != "" {
		return fmt.Errorf("upstream command failed: %s", result.Error)
	}
	if field.FileKind != "media" && result.Type != field.FileKind {
		return fmt.Errorf("--%s expects %s, stdin contains %s", field.Flag, field.FileKind, result.Type)
	}
	if len(result.Outputs) == 0 {
		return fmt.Errorf("stdin project has no outputs")
	}
	if field.Type != "array" && len(result.Outputs) != 1 {
		return fmt.Errorf("--%s expects one output; select a specific URL or path", field.Flag)
	}
	if field.Type == "array" {
		// The piped outputs replace the single "-" among any explicit inputs.
		if err := field.ValidateItemCount(len(values[field.Flag]) - 1 + len(result.Outputs)); err != nil {
			return err
		}
	}
	var refs []string
	for _, output := range result.Outputs {
		ref := pipedMedia(output)
		if ref == "" {
			return fmt.Errorf("stdin output has no path or URL")
		}
		refs = append(refs, ref)
	}
	var expanded []string
	for _, value := range values[field.Flag] {
		if value == "-" {
			expanded = append(expanded, refs...)
		} else {
			expanded = append(expanded, value)
		}
	}
	values[field.Flag] = expanded
	return nil
}

func pipedMedia(output workflow.Output) string {
	if output.Path == "" {
		return output.URL
	}
	// mh download records absolute paths. A different runner may only have the URL.
	if output.URL == "" || !filepath.IsAbs(output.Path) {
		return output.Path
	}
	if _, err := os.Stat(output.Path); !os.IsNotExist(err) {
		return output.Path
	}
	address, err := url.Parse(output.URL)
	if err != nil || address.Scheme != "https" || address.Hostname() == "" || address.User != nil || strings.ContainsRune(output.URL, ' ') {
		return output.Path
	}
	if output.ExpiresAt != "" {
		expiry, err := time.Parse(time.RFC3339, output.ExpiresAt)
		if err != nil || !time.Now().Before(expiry) {
			return output.Path
		}
	}
	return output.URL
}

func readInput(ctx context.Context, input io.Reader, limit int64) ([]byte, error) {
	type readResult struct {
		data []byte
		err  error
	}
	done := make(chan readResult, 1)
	go func() { data, err := io.ReadAll(io.LimitReader(input, limit+1)); done <- readResult{data, err} }()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case read := <-done:
		if read.err != nil {
			return nil, read.err
		}
		if int64(len(read.data)) > limit {
			return nil, fmt.Errorf("stdin exceeds %d bytes", limit)
		}
		return read.data, nil
	}
}
