package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/thedavidweng/zenodo-cli/internal/model"
	"github.com/thedavidweng/zenodo-cli/internal/output"
	"github.com/thedavidweng/zenodo-cli/internal/zenodo"
)

var recordsCmd = &cobra.Command{
	Use:   "records",
	Short: "Manage Zenodo records",
	Long:  "Create, list, view, publish, and manage Zenodo deposit records.",
}

func renderRecordHits(ctx *CmdContext, hits zenodo.HitsList, totalSuffix string) error {
	return ctx.R.Render(ctx.Meta, hits, func() {
		for i := range hits.Hits {
			rec := &hits.Hits[i]
			ctx.R.Human("[%s] %s (%s)\n", rec.ID, rec.Metadata.Title, rec.Status)
		}
		ctx.R.Human("\nTotal: %d%s\n", hits.Total, totalSuffix)
	})
}

var recordsListCmd = &cobra.Command{
	Use:     "list",
	Short:   "List your records",
	Long:    "List all records (draft and published) owned by the authenticated user.",
	Example: "  zenodo records list\n  zenodo records list --json",
	RunE: withAuth("records.list", func(ctx *CmdContext) error {
		resp, err := ctx.Client.ListRecords(ctx.Cmd.Context())
		if err != nil {
			return ctx.R.Failure(ctx.Meta, apiError(err))
		}
		return renderRecordHits(ctx, resp.Hits, "")
	}),
}

var recordsCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new draft record",
	Long: `Create a new draft record on Zenodo.

Use --title and --description for a quick record, or --metadata for full control
(--metadata overrides --title and --description). The new record is a draft;
use "records publish" to make it public.`,
	Example: `  zenodo records create --title "My Dataset" --description "Research data"
  zenodo records create --metadata meta.json
  zenodo records create --title "Test" --dry-run`,
	RunE: withAuth("records.create", func(ctx *CmdContext) error {
		title, _ := ctx.Cmd.Flags().GetString("title")
		metadataFile, _ := ctx.Cmd.Flags().GetString("metadata")

		return runGatedAction(ctx, RiskMediumWrite, Plan{
			Action:    "create_record",
			HumanMsg:  "Would create draft record (title=%q, metadata=%s)\n",
			HumanArgs: []any{title, metadataFile},
		}, func() error {
			description, _ := ctx.Cmd.Flags().GetString("description")

			var meta any
			if metadataFile != "" {
				data, err := os.ReadFile(metadataFile)
				if err != nil {
					return ctx.R.Failure(ctx.Meta, output.Errorf(model.ErrFilesystem, "reading metadata file: %v", err))
				}
				if !json.Valid(data) {
					var probe json.RawMessage
					err := json.Unmarshal(data, &probe)
					return ctx.R.Failure(ctx.Meta, output.Errorf(model.ErrValidationFailed, "parsing metadata JSON: %v", err))
				}
				meta = json.RawMessage(data)
			} else {
				if title == "" {
					return ctx.R.Failure(ctx.Meta, output.Errorf(model.ErrValidationFailed, "title is required (use --title or --metadata)"))
				}
				meta = zenodo.RecordMetadata{
					Title:           title,
					Description:     description,
					PublicationDate: time.Now().Format("2006-01-02"),
					ResourceType:    zenodo.ResourceType{Type: "dataset"},
				}
			}

			rec, err := ctx.Client.CreateRecord(ctx.Cmd.Context(), meta)
			if err != nil {
				return ctx.R.Failure(ctx.Meta, apiError(err))
			}
			return ctx.R.Render(ctx.Meta, rec, func() {
				ctx.R.Human("Created draft %s: %s\n", rec.ID, rec.Metadata.Title)
			})
		})
	}),
}

var recordsShowCmd = &cobra.Command{
	Use:   "show [ID]",
	Short: "Show record details",
	Long: `Show metadata for a record by its ID.

Tries to fetch the draft first; if none exists, falls back to the published record.`,
	Example: `  zenodo records show 12345
  zenodo records show 12345 --json`,
	Args: cobra.ExactArgs(1),
	RunE: withAuth("records.show", func(ctx *CmdContext) error {
		id := ctx.Args[0]
		rec, err := raceDraftPublishedRead(ctx.Cmd.Context(),
			func(callCtx context.Context) (*zenodo.Record, error) { return ctx.Client.GetDraft(callCtx, id) },
			func(callCtx context.Context) (*zenodo.Record, error) { return ctx.Client.GetRecord(callCtx, id) },
		)
		if err != nil {
			return ctx.R.Failure(ctx.Meta, apiError(err))
		}
		return ctx.R.Render(ctx.Meta, rec, func() {
			ctx.R.Human("ID:          %s\n", rec.ID)
			ctx.R.Human("Title:       %s\n", rec.Metadata.Title)
			ctx.R.Human("Status:      %s\n", rec.Status)
			ctx.R.Human("Created:     %s\n", rec.CreatedAt)
			ctx.R.Human("Updated:     %s\n", rec.UpdatedAt)
			ctx.R.Human("Description: %s\n", rec.Metadata.Description)
		})
	}),
}

var recordsDeleteCmd = &cobra.Command{
	Use:   "delete [ID]",
	Short: "Delete a draft record",
	Long: `Delete a draft record. Published records cannot be deleted.

Requires --confirm because this operation is irreversible.`,
	Example: "  zenodo records delete 12345 --confirm",
	Args:    cobra.ExactArgs(1),
	RunE: withAuth("records.delete", func(ctx *CmdContext) error {
		id := ctx.Args[0]
		return runGatedErrorAction(ctx, RiskHighWrite, Plan{
			Action: "delete_draft", HumanMsg: "Would delete draft %s\n", HumanArgs: []any{id}, Data: map[string]any{"id": id},
		}, func(callCtx context.Context) error {
			return ctx.Client.DeleteDraft(callCtx, id)
		}, map[string]any{"deleted": id}, humanf(ctx, "Deleted draft %s\n", id))
	}),
}

var recordsPublishCmd = &cobra.Command{
	Use:   "publish [ID]",
	Short: "Publish a draft record",
	Long: `Publish a draft record, making it publicly accessible with a DOI.

This is irreversible. Once published, a record cannot be unpublished or deleted.`,
	Example: "  zenodo records publish 12345 --confirm",
	Args:    cobra.ExactArgs(1),
	RunE: withAuth("records.publish", func(ctx *CmdContext) error {
		return runRecordMutation(ctx, RiskHighWrite, "publish_draft", "Would publish draft %s (irreversible)\n", ctx.Client.PublishDraft, func(id string, rec *zenodo.Record) string {
			return fmt.Sprintf("Published %s: %s\n", rec.ID, rec.Metadata.Title)
		})
	}),
}

var recordsNewVersionCmd = &cobra.Command{
	Use:   "new-version [ID]",
	Short: "Create a new draft version of a record",
	Long: `Create a new editable draft from an existing published record.

The new draft inherits metadata and files from the original. You can then
modify it and publish it as a new version.`,
	Example: "  zenodo records new-version 12345",
	Args:    cobra.ExactArgs(1),
	RunE: withAuth("records.new-version", func(ctx *CmdContext) error {
		return runRecordMutation(ctx, RiskMediumWrite, "new_version", "Would create new version draft from %s\n", ctx.Client.NewVersion, func(id string, rec *zenodo.Record) string {
			return fmt.Sprintf("Created new version %s (from %s)\n", rec.ID, id)
		})
	}),
}

var recordsVersionsCmd = &cobra.Command{
	Use:   "versions [ID]",
	Short: "List all versions of a record",
	Long:  "List all versions (published and draft) of a record, showing version number, status, and creation date.",
	Example: `  zenodo records versions 12345
  zenodo records versions 12345 --json`,
	Args: cobra.ExactArgs(1),
	RunE: withAuth("records.versions", func(ctx *CmdContext) error {
		id := ctx.Args[0]
		resp, err := ctx.Client.ListVersions(ctx.Cmd.Context(), id)
		if err != nil {
			return ctx.R.Failure(ctx.Meta, apiError(err))
		}
		return renderRecordHits(ctx, resp.Hits, " versions")
	}),
}

var recordsReserveDOICmd = &cobra.Command{
	Use:   "reserve-doi [ID]",
	Short: "Reserve a DOI for a draft record",
	Long: `Reserve a DOI for a draft record before publishing.

The reserved DOI can be cited immediately, even before the record is published.`,
	Example: "  zenodo records reserve-doi 12345",
	Args:    cobra.ExactArgs(1),
	RunE: withAuth("records.reserve-doi", func(ctx *CmdContext) error {
		return runRecordMutation(ctx, RiskMediumWrite, "reserve_doi", "Would reserve DOI for %s\n", ctx.Client.ReserveDOI, func(id string, rec *zenodo.Record) string {
			return fmt.Sprintf("Reserved DOI for %s\n", rec.ID)
		})
	}),
}

var recordsSubmitCmd = &cobra.Command{
	Use:   "submit [ID]",
	Short: "Submit a draft record for community review",
	Long: `Submit a draft record to a Zenodo community for review and inclusion.

Use --community to specify the community identifier.`,
	Example: `  zenodo records submit 12345 --community my-community
  zenodo records submit 12345 --community my-community --confirm`,
	Args: cobra.ExactArgs(1),
	RunE: withAuth("records.submit", func(ctx *CmdContext) error {
		community, _ := ctx.Cmd.Flags().GetString("community")
		if community == "" {
			return ctx.R.Failure(ctx.Meta, output.Errorf(model.ErrValidationFailed, "--community is required"))
		}
		id := ctx.Args[0]
		data := map[string]any{"id": id, "community": community}
		return runGatedErrorAction(ctx, RiskHighWrite, Plan{
			Action: "submit_to_community", HumanMsg: "Would submit %s to community %s\n", HumanArgs: []any{id, community}, Data: data,
		}, func(callCtx context.Context) error {
			return ctx.Client.SubmitToCommunity(callCtx, id, community)
		}, data, humanf(ctx, "Submitted %s to community %s for review\n", id, community))
	}),
}

var recordsRequestsCmd = &cobra.Command{
	Use:   "requests [QUERY]",
	Short: "List review requests",
	Long: `List community review requests. Optionally filter by query string.

Without a query, lists all requests. Use a record ID as the query to find
requests related to a specific record.`,
	Example: `  zenodo records requests
  zenodo records requests 12345
  zenodo records requests --json`,
	RunE: withAuth("records.requests", func(ctx *CmdContext) error {
		query := ""
		if len(ctx.Args) > 0 {
			query = ctx.Args[0]
		}
		resp, err := ctx.Client.ListRequests(ctx.Cmd.Context(), query)
		if err != nil {
			return ctx.R.Failure(ctx.Meta, apiError(err))
		}
		return renderRecordHits(ctx, resp.Hits, "")
	}),
}

func init() {
	recordsCreateCmd.Flags().String("title", "", "record title")
	recordsCreateCmd.Flags().String("description", "", "record description")
	recordsCreateCmd.Flags().String("metadata", "", "path to JSON metadata file")
	recordsSubmitCmd.Flags().String("community", "", "community identifier")

	recordsCmd.AddCommand(recordsListCmd)
	recordsCmd.AddCommand(recordsCreateCmd)
	recordsCmd.AddCommand(recordsShowCmd)
	recordsCmd.AddCommand(recordsDeleteCmd)
	recordsCmd.AddCommand(recordsPublishCmd)
	recordsCmd.AddCommand(recordsNewVersionCmd)
	recordsCmd.AddCommand(recordsVersionsCmd)
	recordsCmd.AddCommand(recordsReserveDOICmd)
	recordsCmd.AddCommand(recordsSubmitCmd)
	recordsCmd.AddCommand(recordsRequestsCmd)
}
