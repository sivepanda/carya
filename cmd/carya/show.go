package main

import (
	"fmt"
	"os"
	"path/filepath"

	"carya/internal/agent"

	"github.com/spf13/cobra"
)

var showDiff bool

var showCmd = &cobra.Command{
	Use:   "show <agent-or-user> <file>",
	Short: "Print another agent's unfinished version of a file",
	Long: `Print the version of a file in another agent's or teammate's published
state (refs/carya/*): their unfinished work, committed or not, before it is
merged. Use it to code against an interface a peer is still writing.

The id may be shortened to any prefix only one state has. The file is taken
relative to the current directory, or else to the checkout root.

--diff prints their version as a diff against your base branch (carya.base,
else the main checkout's branch, else the default branch) instead.`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		s := mustAgentSession()
		peer, err := s.ResolvePeer(args[0])
		if err != nil {
			fail(err)
		}
		file, err := s.PeerFile(peer, showCandidates(s, args[1]))
		if err != nil {
			fail(err)
		}

		if showDiff {
			base, err := s.DiffBase(peer)
			if err != nil {
				fail(err)
			}
			diff, err := s.PeerDiff(peer, file.Path, base)
			if err != nil {
				fail(err)
			}
			if diff == "" {
				fmt.Printf("%s's %s is the same as on %s.\n", peer.UserID, file.Path, base)
				return
			}
			fmt.Print(diff)
			return
		}

		if !file.Exists {
			fmt.Fprintf(os.Stderr, "%s's unfinished work deletes %s.\n", peer.UserID, file.Path)
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(file.Content)
	},
}

// showCandidates spells path relative to the checkout: from the current
// directory first, then from the checkout root, since the paths Carya prints
// are root-relative.
func showCandidates(s *agent.Session, path string) []string {
	var out []string
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			out = append(out, s.RelPaths([]string{filepath.Join(wd, path)})...)
		}
	}
	return append(out, s.RelPaths([]string{path})...)
}

func init() {
	showCmd.Flags().BoolVar(&showDiff, "diff", false, "show their version as a diff against your base branch")
	rootCmd.AddCommand(showCmd)
}
