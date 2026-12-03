// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/mattermost/mattermost-load-test-ng/defaults"
	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/mattermost/mattermost-load-test-ng/loadtest"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/accesscontrol"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/userpool"
	"github.com/mattermost/mattermost/server/public/model"

	"github.com/spf13/cobra"
)

const (
	defaultTestDataConcurrency = 16
	defaultTestDataSampleSize  = 100

	// The client config key reporting the feature flag gating the channel
	// permission actions used by the policies.
	channelPermissionActionsFlagKey = "FeatureFlagChannelPermissionActions"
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
	existingUsersOnly := ltConfig.UsersConfiguration.ExistingUsersOnly
	if !acConfig.Enable && !existingUsersOnly {
		return errors.New("nothing to set up: set AccessControlConfiguration.Enable and/or UsersConfiguration.ExistingUsersOnly in the load-test config")
	}

	serverURL, err := cmd.Flags().GetString("server-url")
	if err != nil {
		return err
	}
	usersFile, err := cmd.Flags().GetString("users-file")
	if err != nil {
		return err
	}
	skipUpload, err := cmd.Flags().GetBool("skip-upload")
	if err != nil {
		return err
	}

	var t *terraform.Terraform
	getTerraform := func() (*terraform.Terraform, error) {
		if t != nil {
			return t, nil
		}
		var err error
		t, err = terraform.New("", config)
		if err != nil {
			return nil, fmt.Errorf("failed to create terraform engine: %w", err)
		}
		return t, nil
	}

	if serverURL == "" {
		t, err := getTerraform()
		if err != nil {
			return err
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

	ctx := context.Background()
	client := model.NewAPIv4Client(serverURL)
	if _, _, err := client.Login(ctx, config.AdminEmail, config.AdminPassword); err != nil {
		return fmt.Errorf("failed to log in as %s: %w", config.AdminEmail, err)
	}

	td := ltConfig.TestDataConfiguration
	concurrency := cmp.Or(td.Concurrency, defaultTestDataConcurrency)

	var acManager *accesscontrol.Manager
	if acConfig.Enable {
		fmt.Printf("Setting up access control on %s...\n", serverURL)
		if err := checkAccessControlEnabled(ctx, client); err != nil {
			return err
		}
		acManager = accesscontrol.NewManager(acConfig, client)
		if err := acManager.Setup(); err != nil {
			return err
		}
		fmt.Printf("Created %d user attributes, enabled %d session attributes and created %d policies.\n",
			len(acConfig.UserAttributes), len(acConfig.SessionAttributes), len(acConfig.Policies))
	}

	var activeUsers []*model.User
	if existingUsersOnly {
		fmt.Printf("Preparing the users the load-test logs in as on %s...\n", serverURL)
		seeder, err := userpool.New(client, userpool.Config{
			TotalUsers:     td.TotalUsers,
			Password:       td.UserPassword,
			NewUsersPrefix: td.NewUsersPrefix,
			SampleSize:     cmp.Or(td.ChannelMembershipSampleSize, defaultTestDataSampleSize),
			Concurrency:    concurrency,
		})
		if err != nil {
			return err
		}
		res, err := seeder.Run(ctx)
		if err != nil {
			return err
		}
		activeUsers = res.Active
		printUserPoolSummary(res)

		if err := writeUsersFile(&config, usersFile, skipUpload, getTerraform, ltConfig, res, td.UserPassword); err != nil {
			return err
		}
	} else {
		inv, err := userpool.FetchInventory(ctx, client)
		if err != nil {
			return err
		}
		activeUsers = inv.ActiveUsers()
	}

	if acManager != nil {
		fmt.Printf("Assigning user attribute values to %d users...\n", len(activeUsers))
		if err := acManager.AssignAllUserAttributes(ctx, activeUsers, concurrency); err != nil {
			return err
		}
		rates := acConfig.ExpectedPermitRates()
		fmt.Printf("Expected share of users granted access: read %.1f%%, write %.1f%%\n", rates.Read*100, rates.Write*100)
	}

	fmt.Println("Done. The load-test won't change any user attribute while running.")
	return nil
}

// checkAccessControlEnabled checks that the server enforces the permission
// policies set up by the load-test.
func checkAccessControlEnabled(ctx context.Context, client *model.Client4) error {
	cfg, _, err := client.GetConfig(ctx)
	if err != nil {
		return fmt.Errorf("failed to get the server config: %w", err)
	}
	if !model.SafeDereference(cfg.AccessControlSettings.EnableAttributeBasedAccessControl) {
		return errors.New("AccessControlSettings.EnableAttributeBasedAccessControl is disabled on the server")
	}

	clientCfg, _, err := client.GetClientConfig(ctx, "")
	if err != nil {
		return fmt.Errorf("failed to get the client config: %w", err)
	}
	switch value, ok := clientCfg[channelPermissionActionsFlagKey]; {
	case !ok:
		fmt.Printf("Warning: the server doesn't report the ChannelPermissionActions feature flag; channel_read_access and channel_write_access may not be enforced.\n")
	case value != "true":
		return errors.New("the ChannelPermissionActions feature flag is disabled on the server: policies using channel_read_access and channel_write_access are rejected. Enable it (AccessControlSettings.Enable in the deployer config does it) and restart the server")
	}
	return nil
}

func printUserPoolSummary(res *userpool.Result) {
	fmt.Printf("Found %d active, non-bot users and created %d.\n", res.ExistingUsers, len(res.Created))
	fmt.Printf("The load-test can log in as %d users.\n", len(res.Eligible))
	if len(res.Excluded) > 0 {
		var parts []string
		for _, reason := range slices.Sorted(maps.Keys(res.Excluded)) {
			parts = append(parts, fmt.Sprintf("%s: %d", reason, res.Excluded[reason]))
		}
		fmt.Printf("Users the load-test doesn't log in as: %s.\n", strings.Join(parts, ", "))
	}
}

// writeUsersFile saves the credentials of the users the load-test logs in as,
// and uploads them to the agents unless skipUpload is set.
func writeUsersFile(config *deployment.Config, path string, skipUpload bool, getTerraform func() (*terraform.Terraform, error), ltConfig *loadtest.Config, res *userpool.Result, password string) error {
	lines := userpool.CredentialLines(res.Eligible, password)
	if len(lines) == 0 {
		return errors.New("there are no users the load-test can log in as")
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		return fmt.Errorf("failed to write the users file: %w", err)
	}
	fmt.Printf("Saved the credentials of %d users to %s.\n", len(lines), path)

	if skipUpload {
		fmt.Printf("Skipped uploading them: give every agent its own share of %s, at the path set in its UsersConfiguration.UsersFilePath, before starting the load-test.\n", path)
		return nil
	}
	if config.UsersFilePath != "" {
		fmt.Printf("Warning: UsersFilePath is set in the deployer config: deployment create would overwrite the uploaded credentials.\n")
	}

	t, err := getTerraform()
	if err != nil {
		return err
	}
	counts, err := t.UploadUsersFile(lines)
	if err != nil {
		return fmt.Errorf("failed to upload the users file to the agents (use --skip-upload to only save it): %w", err)
	}

	maxPerAgent := ltConfig.UsersConfiguration.MaxActiveUsers
	capacity := 0
	for _, n := range counts {
		capacity += min(n, maxPerAgent)
	}
	fmt.Printf("Uploaded the credentials to %d agents (%d to %d each).\n", len(counts), slices.Min(counts), slices.Max(counts))
	fmt.Printf("The agents can simulate up to %d concurrent users (at most %d per agent, from UsersConfiguration.MaxActiveUsers).\n", capacity, maxPerAgent)
	if capacity < len(lines) {
		fmt.Printf("To simulate all %d users at once, deploy at least %d agents or raise UsersConfiguration.MaxActiveUsers.\n", len(lines), (len(lines)+maxPerAgent-1)/maxPerAgent)
	}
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
