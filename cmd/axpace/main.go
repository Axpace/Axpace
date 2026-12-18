// Command axpace runs and controls an Axpace hub.
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func main() {
	if err := newRoot().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "오류:", err)
		os.Exit(1)
	}
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "axpace",
		Short:         "스페이스(작업 폴더)별 에이전트들이 A2A로 협업하는 허브",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(
		newInitCmd(),
		newServeCmd(),
		newWhoamiCmd(),
		newTokenCmd(),
		newSpaceCmd(),
		newRunnerCmd(),
		newWorkCmd(),
		newSendCmd(),
		newTaskCmd(),
		newInboxCmd(),
		newReplyCmd(),
		newRespondCmd(),
		newMCPCmd(),
		newStopCmd(),
		newRestartCmd(),
		newTunnelCmd(),
		newRelayCmd(),
		newAutostartCmd(),
		newPeerCmd(),
		newFindCmd(),
		newChooseCmd(),
		newApproveCmd(true),
		newApproveCmd(false),
		newRateCmd(),
		newCreditsCmd(),
		newDirectoryCmd(),
		newPlatformCmd(),
		newLoginCmd(),
	)
	return root
}
