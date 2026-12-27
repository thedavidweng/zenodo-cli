package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/thedavidweng/zenodo-cli/internal/model"
	"github.com/thedavidweng/zenodo-cli/internal/output"
	"github.com/thedavidweng/zenodo-cli/internal/zenodo"
)

var apiCmd = &cobra.Command{
	Use:   "api",
	Short: "Direct Zenodo API access",
	Long: `Send raw requests to any Zenodo InvenioRDM API endpoint.

This is an escape hatch for operations not covered by higher-level commands.
Paths are relative to the API base (e.g. /api/records, /api/records/12345/draft).`,
}

var apiGetCmd = &cobra.Command{
	Use:   "get [PATH]",
	Short: "Send a GET request to the Zenodo API",
	Long:  "Send a GET request to the specified API path and return the JSON response.",
	Example: `  zenodo api get /api/records/12345
  zenodo api get /api/user/records --json`,
	Args: cobra.ExactArgs(1),
	RunE: withAuth("api.get", func(ctx *CmdContext) error {
		path := zenodo.EnsureLeadingSlash(ctx.Args[0])
		accept, contentType := mediaTypes(ctx)

		var result json.RawMessage
		err := ctx.Client.DoWithMedia(ctx.Cmd.Context(), "GET", path, accept, contentType, nil, &result)
		if err != nil {
			return ctx.R.Failure(ctx.Meta, apiError(err))
		}

		if ctx.App.JSON {
			return ctx.R.Success(ctx.Meta, rawData(result), nil)
		}
		return printJSON(ctx, result)
	}),
}

var (
	apiPostCmd   = newApiWriteCmd("POST")
	apiPutCmd    = newApiWriteCmd("PUT")
	apiDeleteCmd = newApiWriteCmd("DELETE")
)

const rdmMediaType = "application/vnd.inveniordm.v1+json"

func mediaTypes(ctx *CmdContext) (accept, contentType string) {
	accept, _ = ctx.Cmd.Flags().GetString("accept")
	contentType, _ = ctx.Cmd.Flags().GetString("content-type")
	return accept, contentType
}

var draftPath = regexp.MustCompile(`^/api/records/[^/]+/draft/?$`)

// looksLegacyJSON reports whether raw uses the legacy Zenodo metadata schema
// (creators[].name or upload_type) rather than InvenioRDM's.
func looksLegacyJSON(raw []byte) bool {
	var probe struct {
		Metadata struct {
			UploadType json.RawMessage `json:"upload_type"`
			Creators   json.RawMessage `json:"creators"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return false
	}
	if len(probe.Metadata.UploadType) != 0 {
		return true
	}
	var creators []json.RawMessage
	if err := json.Unmarshal(probe.Metadata.Creators, &creators); err != nil {
		return false
	}
	for _, rawCreator := range creators {
		var creator struct {
			Name        json.RawMessage `json:"name"`
			PersonOrOrg json.RawMessage `json:"person_or_org"`
		}
		if err := json.Unmarshal(rawCreator, &creator); err != nil {
			continue
		}
		if len(creator.Name) != 0 && len(creator.PersonOrOrg) == 0 {
			return true
		}
	}
	return false
}

func newApiWriteCmd(method string) *cobra.Command {
	var example string
	switch method {
	case "POST":
		example = `  zenodo api post /api/records --data '{"metadata":{"title":"Test"}}'
  zenodo api post /api/records/12345/draft/actions/publish --confirm`
	case "PUT":
		example = `  zenodo api put /api/records/12345/draft --content-type application/vnd.inveniordm.v1+json --data "$(cat rdm.json)" --confirm`
	case "DELETE":
		example = `  zenodo api delete /api/records/12345/draft --confirm`
	}

	return &cobra.Command{
		Use:   strings.ToLower(method),
		Short: fmt.Sprintf("Send a %s request to the Zenodo API", method),
		Long: fmt.Sprintf(`Send a %s request with a JSON body to the specified API path.

Use --data to provide the JSON request body. Without --data, sends an empty body.

The draft endpoints speak InvenioRDM. Fetch with --accept %[2]s and send
with --content-type %[2]s to edit a draft; legacy-format bodies PUT to a
draft are rejected because they silently drop creators, license and more.`, method, rdmMediaType),
		Example: example,
		Args:    cobra.ExactArgs(1),
		RunE: withAuth("api."+strings.ToLower(method), func(ctx *CmdContext) error {
			path := zenodo.EnsureLeadingSlash(ctx.Args[0])
			data, _ := ctx.Cmd.Flags().GetString("data")
			accept, contentType := mediaTypes(ctx)

			proceed, err := ctx.Gate.Allow(RiskHighWrite, Plan{
				HumanMsg:  fmt.Sprintf("Would %s to %%s\n", method),
				HumanArgs: []any{path},
				Data:      map[string]any{"method": method, "path": path},
			})
			if err != nil {
				return err
			}
			if !proceed {
				if data != "" {
					ctx.R.Human("  body: %s\n", data)
				}
				return nil
			}

			var body any
			var raw []byte
			if data != "" {
				raw = []byte(data)
				if !json.Valid(raw) {
					var probe json.RawMessage
					err := json.Unmarshal(raw, &probe)
					return ctx.R.Failure(ctx.Meta, output.Errorf(model.ErrValidationFailed, "invalid JSON data: %v", err))
				}
				body = json.RawMessage(raw)
			}

			if method == "PUT" && draftPath.MatchString(path) && contentType == "" && looksLegacyJSON(raw) {
				return ctx.R.Failure(ctx.Meta, output.Errorf(model.ErrValidationFailed,
					"body uses the legacy Zenodo schema, which the InvenioRDM draft endpoint would silently truncate (dropping creators, license, ...); GET with --accept %s and PUT with --content-type %s", rdmMediaType, rdmMediaType))
			}

			var result json.RawMessage
			err = ctx.Client.DoWithMedia(ctx.Cmd.Context(), method, path, accept, contentType, body, &result)
			if err != nil {
				return ctx.R.Failure(ctx.Meta, apiError(err))
			}

			if ctx.App.JSON {
				return ctx.R.Success(ctx.Meta, rawData(result), nil)
			}
			return printJSON(ctx, result)
		}),
	}
}

func printJSON(ctx *CmdContext, v any) error {
	w := ctx.Cmd.OutOrStdout()
	if raw, ok := v.(json.RawMessage); ok {
		if len(raw) == 0 {
			raw = json.RawMessage("null")
		}
		if !ctx.App.Pretty {
			if _, err := w.Write(raw); err != nil {
				return err
			}
			_, err := w.Write([]byte{'\n'})
			return err
		}
		var buf bytes.Buffer
		if err := json.Indent(&buf, raw, "", "  "); err != nil {
			return err
		}
		buf.WriteByte('\n')
		_, err := w.Write(buf.Bytes())
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// rawData wraps a raw JSON payload for the envelope, keeping a nil interface
// for empty (e.g. 204 No Content) responses so `data` stays omitted.
func rawData(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return raw
}

func init() {
	apiPostCmd.Flags().String("data", "", "JSON data to send in request body")
	apiPutCmd.Flags().String("data", "", "JSON data to send in request body")
	for _, c := range []*cobra.Command{apiGetCmd, apiPostCmd, apiPutCmd, apiDeleteCmd} {
		c.Flags().String("accept", "", "Accept header (e.g. "+rdmMediaType+")")
	}
	for _, c := range []*cobra.Command{apiPostCmd, apiPutCmd, apiDeleteCmd} {
		c.Flags().String("content-type", "", "Content-Type header (e.g. "+rdmMediaType+")")
	}

	apiCmd.AddCommand(apiGetCmd)
	apiCmd.AddCommand(apiPostCmd)
	apiCmd.AddCommand(apiPutCmd)
	apiCmd.AddCommand(apiDeleteCmd)
}
