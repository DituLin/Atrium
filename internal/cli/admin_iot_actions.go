package cli

import (
	"errors"
	"net/http"

	"github.com/DituLin/Atrium/internal/integration"
	"github.com/oklog/ulid/v2"
	"github.com/spf13/cobra"
)

func newAdminIoTActionsCmd(f *adminFlags) *cobra.Command {
	const prefix = "/api/v1/admin/iot/actions/operations/"
	root := &cobra.Command{Use: "iot-actions", Short: "Inspect and approve an exact device operation"}
	var confirm bool
	cmd := func(approve bool) *cobra.Command {
		use := "show <operation-id>"
		if approve {
			use = "approve <operation-id>"
		}
		return &cobra.Command{Use: use, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := ulid.ParseStrict(args[0]); err != nil {
				return errors.New("invalid operation ID")
			}
			if approve && !confirm {
				return errors.New("inspect the operation with show, then use --confirm to approve it")
			}
			client, err := f.client()
			if err != nil {
				return err
			}
			var result integration.Response[integration.ActionOperation]
			method, path := http.MethodGet, prefix+args[0]
			var body any
			if approve {
				method, path, body = http.MethodPost, path+"/approve", map[string]bool{"confirm": true}
			}
			if err := client.Do(cmd.Context(), method, path, body, &result); err != nil {
				return err
			}
			return printJSON(cmd.OutOrStdout(), result.Data)
		}}
	}
	approve := cmd(true)
	approve.Flags().BoolVar(&confirm, "confirm", false, "confirm the exact operation shown by the preview")
	root.AddCommand(cmd(false), approve)
	return root
}
