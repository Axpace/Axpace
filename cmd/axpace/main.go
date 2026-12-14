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
		Short:         "에이전트들이 A2A로 서로 일을 맡기고 받는 허브",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(
		newInitCmd(),
		newServeCmd(),
		newWhoamiCmd(),
		newTokenCmd(),
		newAgentCmd(),
		newWorkCmd(),
		newSendCmd(),
		newTaskCmd(),
		newInboxCmd(),
		newReplyCmd(),
		newMCPCmd(),
		newStopCmd(),
		newRestartCmd(),
		newTunnelCmd(),
		newAutostartCmd(),
		newPeerCmd(),
		newFindCmd(),
		newChooseCmd(),
		newApproveCmd(true),
		newApproveCmd(false),
		newRateCmd(),
		newDirectoryCmd(),
	)
	return root
}
