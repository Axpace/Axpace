// Command axpace runs and controls an Axpace hub.
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	if err := newRoot().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, tr("error:", "오류:"), err)
		os.Exit(1)
	}
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "axpace",
		Short:         tr("Hub where agents in Spaces (working folders) collaborate over A2A", "스페이스(작업 폴더)별 에이전트들이 A2A로 협업하는 허브"),
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(
		newVersionCmd(),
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

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: tr("Print version information", "버전 정보를 출력합니다"),
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "axpace %s (%s, %s)\n", version, commit, date)
		},
	}
}
