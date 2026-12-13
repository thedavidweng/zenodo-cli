package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/spf13/cobra"

	"github.com/thedavidweng/zenodo-cli/internal/model"
	"github.com/thedavidweng/zenodo-cli/internal/output"
)

var filesCmd = &cobra.Command{
	Use:   "files",
	Short: "Manage files in Zenodo records",
	Long:  "Upload, list, and download files attached to Zenodo records.",
}

func runFileBatch(ctx context.Context, items []string, workers int, fn func(context.Context, string) error) error {
	batchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error

loop:
	for _, item := range items {
		if batchCtx.Err() != nil {
			break
		}
		select {
		case sem <- struct{}{}:
			if batchCtx.Err() != nil {
				<-sem
				break loop
			}
		case <-batchCtx.Done():
			break loop
		}
		wg.Add(1)
		go func(item string) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(ctx, item); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				cancel()
			}
		}(item)
	}
	wg.Wait()

	mu.Lock()
	err := firstErr
	mu.Unlock()
	if err != nil {
		return err
	}
	return ctx.Err()
}

func runFilesBatch(ctx *CmdContext, risk RiskTier, humanMsg string, items []string, successVerb string, label func(string) string, op func(context.Context, string) error) error {
	id := ctx.Args[0]
	return runGatedAction(ctx, risk, Plan{
		HumanMsg:  humanMsg,
		HumanArgs: []any{items[0], id},
		Data:      map[string]any{"record_id": id, "files": items, "count": len(items)},
	}, func() error {
		if err := runFileBatch(ctx.Cmd.Context(), items, 4, op); err != nil {
			if errors.Is(err, context.Canceled) {
				return ctx.R.Failure(ctx.Meta, output.Errorf(model.ErrInterrupted, "interrupted"))
			}
			return ctx.R.Failure(ctx.Meta, apiError(err))
		}
		return ctx.R.Render(ctx.Meta, map[string]any{
			"record_id": id,
			"files":     items,
			"count":     len(items),
		}, func() {
			for _, item := range items {
				ctx.R.Human("%s %s\n", successVerb, label(item))
			}
		})
	})
}

var filesUploadCmd = &cobra.Command{
	Use:   "upload [ID] [FILE...]",
	Short: "Upload files to a draft record",
	Long: `Upload one or more local files to a draft record.

Files are uploaded via the three-step InvenioRDM process: init, content upload, commit.
The record must be a draft (not published).`,
	Example: `  zenodo files upload 12345 data.csv
  zenodo files upload 12345 data.csv results.json
  zenodo files upload 12345 *.csv --dry-run`,
	Args: cobra.MinimumNArgs(2),
	RunE: withAuth("files.upload", func(ctx *CmdContext) error {
		id := ctx.Args[0]
		files := ctx.Args[1:]
		return runFilesBatch(ctx, RiskMediumWrite, "Would upload %s to %s\n", files, "Uploaded", filepath.Base, func(batchCtx context.Context, filePath string) error {
			if err := ctx.Client.UploadFile(batchCtx, id, filePath); err != nil {
				return fmt.Errorf("uploading %s: %w", filePath, err)
			}
			return nil
		})
	}),
}

var filesListCmd = &cobra.Command{
	Use:   "list [ID]",
	Short: "List files in a record",
	Long: `List all files attached to a record.

Tries the draft file list first; if the record is published (no draft), falls back
to the published file list.`,
	Example: `  zenodo files list 12345
  zenodo files list 12345 --json`,
	Args: cobra.ExactArgs(1),
	RunE: withAuth("files.list", func(ctx *CmdContext) error {
		id := ctx.Args[0]
		files, err := ctx.Client.ListFiles(ctx.Cmd.Context(), id)
		if err != nil {
			files, err = ctx.Client.ListPublishedFiles(ctx.Cmd.Context(), id)
			if err != nil {
				return ctx.R.Failure(ctx.Meta, apiError(err))
			}
		}
		return ctx.R.Render(ctx.Meta, map[string]any{
			"record_id": id,
			"files":     files,
		}, func() {
			for _, f := range files {
				ctx.R.Human("%s (%d bytes)\n", f.Key, f.Size)
			}
		})
	}),
}

var filesDeleteCmd = &cobra.Command{
	Use:   "delete [ID] [FILE...]",
	Short: "Delete files from a draft record",
	Long: `Delete one or more files from a draft record by filename.

Only works on draft records. Published records cannot have files removed.`,
	Example: `  zenodo files delete 12345 data.csv
  zenodo files delete 12345 data.csv results.json --confirm`,
	Args: cobra.MinimumNArgs(2),
	RunE: withAuth("files.delete", func(ctx *CmdContext) error {
		id := ctx.Args[0]
		filenames := ctx.Args[1:]
		return runFilesBatch(ctx, RiskHighWrite, "Would delete %s from %s\n", filenames, "Deleted", func(name string) string { return name }, func(batchCtx context.Context, name string) error {
			if err := ctx.Client.DeleteFile(batchCtx, id, name); err != nil {
				return fmt.Errorf("deleting %s: %w", name, err)
			}
			return nil
		})
	}),
}

var filesDownloadCmd = &cobra.Command{
	Use:   "download [ID]",
	Short: "Download files from a published record",
	Long: `Download all files from a published record to a local directory.

Use --dest to choose where files are saved (default: current directory).
Use --latest to resolve the latest published version before downloading.`,
	Example: `  zenodo files download 12345
  zenodo files download 12345 --dest ./data
  zenodo files download 12345 --latest --dest ./data`,
	Args: cobra.ExactArgs(1),
	RunE: withAuth("files.download", func(ctx *CmdContext) error {
		id := ctx.Args[0]
		dest, _ := ctx.Cmd.Flags().GetString("dest")
		latest, _ := ctx.Cmd.Flags().GetBool("latest")
		if dest == "" {
			dest = "."
		}

		if latest {
			resolved, err := ctx.Client.ResolveLatest(ctx.Cmd.Context(), id)
			if err != nil {
				return ctx.R.Failure(ctx.Meta, apiError(fmt.Errorf("resolving latest version: %w", err)))
			}
			if resolved != id {
				ctx.R.Human("Resolved latest version: %s -> %s\n", id, resolved)
				id = resolved
			}
		}

		proceed, err := ctx.Gate.Allow(RiskRead, Plan{
			HumanMsg:  "Would download files from %s to %s\n",
			HumanArgs: []any{id, dest},
			Data:      map[string]any{"record_id": id, "dest": dest},
		})
		if err != nil {
			return err
		}
		if !proceed {
			return nil
		}

		if err := ctx.Client.DownloadRecord(ctx.Cmd.Context(), id, dest); err != nil {
			return ctx.R.Failure(ctx.Meta, apiError(err))
		}
		return ctx.R.Render(ctx.Meta, map[string]any{
			"record_id": id,
			"dest":      dest,
		}, func() {
			ctx.R.Human("Downloaded files from %s to %s\n", id, dest)
		})
	}),
}

var filesInfoCmd = &cobra.Command{
	Use:   "info [ID] [FILE]",
	Short: "Show metadata for a single file",
	Long:  "Show metadata (name, size, checksum) for a single file in a draft record.",
	Example: `  zenodo files info 12345 data.csv
  zenodo files info 12345 data.csv --json`,
	Args: cobra.ExactArgs(2),
	RunE: withAuth("files.info", func(ctx *CmdContext) error {
		id := ctx.Args[0]
		filename := ctx.Args[1]
		f, err := ctx.Client.GetFile(ctx.Cmd.Context(), id, filename)
		if err != nil {
			return ctx.R.Failure(ctx.Meta, apiError(err))
		}
		return ctx.R.Render(ctx.Meta, f, func() {
			ctx.R.Human("Key:      %s\n", f.Key)
			ctx.R.Human("Size:     %d bytes\n", f.Size)
			ctx.R.Human("Checksum: %s\n", f.Checksum)
		})
	}),
}

var filesImportCmd = &cobra.Command{
	Use:   "import [ID]",
	Short: "Import files from the previous version",
	Long: `Import all files from the previous published version into a new draft.

Use this after "records new-version" to carry over files from the original record
without re-uploading them.`,
	Example: `  zenodo files import 12345
  zenodo files import 12345 --dry-run`,
	Args: cobra.ExactArgs(1),
	RunE: withAuth("files.import", func(ctx *CmdContext) error {
		id := ctx.Args[0]
		proceed, err := ctx.Gate.Allow(RiskMediumWrite, Plan{
			Action:    "files_import",
			HumanMsg:  "Would import files from previous version into %s\n",
			HumanArgs: []any{id},
			Data:      map[string]any{"record_id": id},
		})
		if err != nil {
			return err
		}
		if !proceed {
			return nil
		}
		if err := ctx.Client.ImportFiles(ctx.Cmd.Context(), id); err != nil {
			return ctx.R.Failure(ctx.Meta, apiError(err))
		}
		return ctx.R.Render(ctx.Meta, map[string]any{
			"record_id": id,
			"action":    "files_imported",
		}, func() {
			ctx.R.Human("Imported files from previous version into %s\n", id)
		})
	}),
}

func init() {
	filesDownloadCmd.Flags().String("dest", ".", "destination directory")
	filesDownloadCmd.Flags().Bool("latest", false, "resolve and download the latest version")

	filesCmd.AddCommand(filesUploadCmd)
	filesCmd.AddCommand(filesListCmd)
	filesCmd.AddCommand(filesDownloadCmd)
	filesCmd.AddCommand(filesDeleteCmd)
	filesCmd.AddCommand(filesInfoCmd)
	filesCmd.AddCommand(filesImportCmd)
}
