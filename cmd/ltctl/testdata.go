// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/mattermost/mattermost-load-test-ng/defaults"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/mattermost/mattermost-load-test-ng/loadtest"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/accesscontrol"
	"github.com/mattermost/mattermost/server/public/model"

	"github.com/spf13/cobra"
)

func RunTestDataCmdF(cmd *cobra.Command, args []string) error {
	config, err := getConfig(cmd)
	if err != nil {
		return err
	}

	ltConfigPath, err := cmd.Flags().GetString("loadtest-config")
	if err != nil {
		return err
	}
	ltConfig, err := loadtest.ReadConfig(ltConfigPath)
	if err != nil {
		return fmt.Errorf("failed to read load-test config: %w", err)
	}
	if err := defaults.Validate(*ltConfig); err != nil {
		return fmt.Errorf("failed to validate load-test config: %w", err)
	}

	acConfig := ltConfig.AccessControlConfiguration
	if !acConfig.Enable {
		// Without it, the simulated users don't send their session attributes
		// and would be denied access to every channel once the policies exist.
		return errors.New("AccessControlConfiguration.Enable must be true in the load-test config")
	}

	serverURL, err := cmd.Flags().GetString("server-url")
	if err != nil {
		return err
	}
	if serverURL == "" {
		t, err := terraform.New("", config)
		if err != nil {
			return fmt.Errorf("failed to create terraform engine: %w", err)
		}
		output, err := t.Output()
		if err != nil {
			return fmt.Errorf("could not parse output: %w", err)
		}
		if !output.HasAppServers() {
			return errors.New("no active deployment found")
		}
		serverURL = publicServerURL(output)
	}

	fmt.Printf("Setting up access control on %s...\n", serverURL)

	client := model.NewAPIv4Client(serverURL)
	if _, _, err := client.Login(context.Background(), config.AdminEmail, config.AdminPassword); err != nil {
		return fmt.Errorf("failed to log in as %s: %w", config.AdminEmail, err)
	}

	if err := accesscontrol.NewManager(acConfig, client).Setup(); err != nil {
		return err
	}

	rates := acConfig.ExpectedPermitRates()
	fmt.Printf("Created %d user attributes, enabled %d session attributes and created %d policies.\n",
		len(acConfig.UserAttributes), len(acConfig.SessionAttributes), len(acConfig.Policies))
	fmt.Printf("Expected share of users granted access: read %.1f%%, write %.1f%%\n", rates.Read*100, rates.Write*100)

	return nil
}

// publicServerURL returns the URL at which the deployed Mattermost server can
// be reached from the machine running ltctl. It's the same URL shown by
// `ltctl deployment info`: SiteURL can't be used since it only resolves on the
// deployed instances.
func publicServerURL(output *terraform.Output) string {
	if output.HasProxy() {
		return "http://" + output.Proxies[0].GetConnectionDNS()
	}
	return "http://" + output.Instances[0].GetConnectionDNS() + ":8065"
}
