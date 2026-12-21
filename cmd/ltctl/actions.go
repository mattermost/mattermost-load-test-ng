// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/simulcontroller"
	"github.com/spf13/cobra"
)

// RunActionsListCmdF prints the actions of the simulation, with the weight and
// the share of the picks that each gets under a controller configuration.
func RunActionsListCmdF(cmd *cobra.Command, _ []string) error {
	configPath, err := cmd.Flags().GetString("controller-config")
	if err != nil {
		return err
	}
	versionFlag, err := cmd.Flags().GetString("server-version")
	if err != nil {
		return err
	}

	config, err := simulcontroller.ReadConfig(configPath)
	if err != nil {
		return fmt.Errorf("could not read the controller configuration: %w", err)
	}

	serverVersion := simulcontroller.AnyServerVersion
	if versionFlag != "" {
		serverVersion, err = semver.ParseTolerant(versionFlag)
		if err != nil {
			return fmt.Errorf("invalid server version %q: %w", versionFlag, err)
		}
	}

	infos, err := simulcontroller.ListActions(config, serverVersion)
	if err != nil {
		return err
	}

	return printActions(cmd.OutOrStdout(), infos)
}

// printActions prints the actions in a table. The ones that are off are listed
// too, as it is how to find the ones that can be turned on.
func printActions(out io.Writer, infos []simulcontroller.ActionInfo) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ACTION\tWEIGHT\tSHARE\tMIN SERVER\tNOTE")

	var on, off int
	for _, a := range infos {
		weight, share, note := "0", "-", "off"
		switch {
		case !a.Supported:
			note = "needs a newer server"
		case a.Weight > 0:
			on++
			weight = fmt.Sprintf("%g", a.Weight)
			share = fmt.Sprintf("%.4f%%", a.Share)
			note = ""
		}
		if a.Weight == 0 {
			off++
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", a.Name, weight, share, a.MinServerVersion, strings.TrimSpace(note))
	}
	if err := w.Flush(); err != nil {
		return err
	}

	_, err := fmt.Fprintf(out, "\n%d actions on, %d off\n", on, off)
	return err
}

// newActionsListCmd returns the command that lists the actions of the simulation.
func newActionsListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the actions of the simulation, with their weights",
		Long: `List the actions that the simulated users can run, with the weight and the share
of the picks that each gets under a simulative controller configuration. Actions that are off are
listed too, which is how to find the ones that can be turned on.`,
		RunE: RunActionsListCmdF,
		Args: cobra.NoArgs,
	}
	cmd.Flags().String("controller-config", "", "path to the simulative controller configuration to use (default: ./config/simulcontroller.json, or the defaults if it does not exist)")
	cmd.Flags().String("server-version", "", "leave out the actions that need a server newer than this version (default: none)")
	return cmd
}
