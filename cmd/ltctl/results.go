// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/mattermost/mattermost-load-test-ng/comparison"
	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/mattermost/mattermost-load-test-ng/deployment/export"

	"github.com/spf13/cobra"
)

// resultsDeploymentConfig returns the deployer config of the deployment to
// export: the main one, or a comparison deployment with --deployment-id.
func resultsDeploymentConfig(cmd *cobra.Command) (deployment.Config, string, error) {
	cfg, err := getConfig(cmd)
	if err != nil {
		return cfg, "", err
	}
	id, _ := cmd.Flags().GetString("deployment-id")
	if id == "" {
		return cfg, "", nil
	}
	cmpPath, _ := cmd.Flags().GetString("comparison-config")
	if cmpPath == "" {
		return cfg, "", errors.New("--deployment-id requires --comparison-config")
	}
	cmpCfg, err := comparison.ReadConfig(cmpPath)
	if err != nil {
		return cfg, "", fmt.Errorf("failed to read comparison config: %w", err)
	}
	cmp, err := comparison.New(cmpCfg, &cfg)
	if err != nil {
		return cfg, "", fmt.Errorf("failed to initialize comparison object: %w", err)
	}
	dpCfg, ok := cmp.DeploymentConfig(id)
	if !ok {
		return cfg, "", fmt.Errorf("unknown deployment %q (have %s)", id, strings.Join(cmp.GetDeploymentIds(), ", "))
	}
	return dpCfg, id, nil
}

// signalContext returns a context cancelled by the first SIGINT or SIGTERM.
// The handler is then removed, so a second signal kills the process at once;
// the metrics services are restarted by the export's guard unit either way.
func signalContext() (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx, stop
}

func RunResultsExportCmdF(cmd *cobra.Command, args []string) error {
	if os.Getenv("SSH_AUTH_SOCK") == "" {
		return fmt.Errorf("ssh agent not running. Please run eval \"$(ssh-agent -s)\" and then ssh-add")
	}
	cfg, id, err := resultsDeploymentConfig(cmd)
	if err != nil {
		return err
	}

	flags := cmd.Flags()
	opts := export.Options{
		DeploymentID: id,
		Config:       cfg,
		S3Prefix:     cfg.ExportSettings.S3Prefix,
	}
	opts.Resume, _ = flags.GetString("resume")
	if opts.Resume == "" {
		// A resumed export keeps its own destinations.
		opts.OutputDir = cfg.ExportSettings.OutputDir
		opts.S3Bucket = cfg.ExportSettings.S3Bucket
	}
	if flags.Changed("output-dir") {
		opts.OutputDir, _ = flags.GetString("output-dir")
	}
	if flags.Changed("s3-bucket") {
		opts.S3Bucket, _ = flags.GetString("s3-bucket")
	}
	if flags.Changed("s3-prefix") {
		opts.S3Prefix, _ = flags.GetString("s3-prefix")
	}
	opts.Skip, _ = flags.GetStringSlice("skip")
	opts.ExactCounts, _ = flags.GetBool("exact-counts")
	if opts.OutputDir == "" && opts.S3Bucket == "" && opts.Resume == "" {
		return errors.New("no destination: pass --output-dir and/or --s3-bucket, or set ExportSettings.OutputDir / ExportSettings.S3Bucket")
	}

	ctx, cancel := signalContext()
	defer cancel()

	res, err := export.Run(ctx, opts)
	if err != nil {
		return err
	}
	export.LogResult(res)
	for dest, root := range res.Roots {
		fmt.Printf("%s: %s\n", dest, root)
	}
	if !res.OK() {
		return fmt.Errorf("the export is incomplete: failed components: [%s], objects not uploaded: %d; rerun with --resume %s to complete it",
			strings.Join(res.Failed, ", "), len(res.UploadFailed), anyRoot(res.Roots))
	}
	return nil
}

func anyRoot(roots map[string]string) string {
	if r, ok := roots[export.DestLocal]; ok {
		return r
	}
	return roots[export.DestS3]
}

func RunResultsViewCmdF(cmd *cobra.Command, args []string) error {
	down, _ := cmd.Flags().GetBool("down")
	port, _ := cmd.Flags().GetInt("port")

	ctx, cancel := signalContext()
	defer cancel()

	url, err := export.View(ctx, export.ViewOptions{Source: args[0], Port: port, Down: down})
	if err != nil {
		return err
	}
	if !down {
		fmt.Printf("Grafana is starting at %s (dashboards are in the %q folder and the exported folders).\n", url, "Load test export")
		fmt.Printf("Stop it with: ltctl results view --down %s\n", args[0])
	}
	return nil
}

func resultsCommand() *cobra.Command {
	resultsCmd := &cobra.Command{
		Use:   "results",
		Short: "Export the results of a load-test deployment, and view exports locally",
	}

	exportCmd := &cobra.Command{
		Use:   "export",
		Short: "Export metrics, logs, profiles, AWS metrics and a Mattermost summary of the deployment",
		Long: "Export everything needed to analyse the load test after the deployment is destroyed: " +
			"the Prometheus, Loki and Pyroscope data, Grafana dashboards, AWS CloudWatch, Performance Insights and " +
			"Enhanced Monitoring metrics, RDS logs, server logs and configs, and a summary of the Mattermost database. " +
			"The metrics services are stopped for a few minutes while their data is archived.",
		Example: "ltctl results export --output-dir ./exports\nltctl results export --s3-bucket my-results-bucket\nltctl results export --resume ./exports/mycluster/20261207T101500Z",
		Args:    cobra.NoArgs,
		RunE:    RunResultsExportCmdF,
	}
	exportCmd.Flags().String("output-dir", "", "local directory to write the export to (default: ExportSettings.OutputDir)")
	exportCmd.Flags().String("s3-bucket", "", "existing S3 bucket to upload the export to (default: ExportSettings.S3Bucket)")
	exportCmd.Flags().String("s3-prefix", "", "key prefix in the S3 bucket (default: ExportSettings.S3Prefix)")
	exportCmd.Flags().StringSlice("skip", nil, "components to skip: "+strings.Join(export.AllComponents, ", ")+", or the groups metrics-node and aws")
	exportCmd.Flags().Bool("exact-counts", false, "count rows of large Mattermost tables exactly instead of estimating them (slower)")
	exportCmd.Flags().String("resume", "", "root of an incomplete export (directory or s3:// URL) to complete")
	exportCmd.Flags().String("deployment-id", "", "comparison deployment to export (requires --comparison-config)")
	exportCmd.Flags().String("comparison-config", "", "path to the comparison config, with --deployment-id")

	viewCmd := &cobra.Command{
		Use:     "view <export dir | s3://bucket/prefix/cluster/export-id>",
		Short:   "Browse an export in a local Grafana (docker compose)",
		Example: "ltctl results view ./exports/mycluster/20261207T101500Z\nltctl results view --down ./exports/mycluster/20261207T101500Z",
		Args:    cobra.ExactArgs(1),
		RunE:    RunResultsViewCmdF,
	}
	viewCmd.Flags().Bool("down", false, "stop the viewer of this export")
	viewCmd.Flags().Int("port", 0, fmt.Sprintf("local port for Grafana, bound to 127.0.0.1 (default: the port of the previous run, else the first free one from %d)", export.DefaultViewerPort))

	resultsCmd.AddCommand(exportCmd, viewCmd)
	return resultsCmd
}
