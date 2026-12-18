// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform/ssh"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// CollectItem is a file or command output collected from an instance. It is
// shared by `ltctl collect` and the results export.
type CollectItem struct {
	Instance string
	// Src is the remote file path; empty for command items.
	Src string
	// Cmd is a command whose output is collected, saved as OutputName.
	Cmd        string
	OutputName string
	Compress   bool
	// Modifier, if not nil, transforms the content before it is saved.
	Modifier func([]byte) ([]byte, error)
}

// SanitizeMattermostConfig removes secrets from a Mattermost config.json.
func SanitizeMattermostConfig(input []byte) ([]byte, error) {
	var cfg model.Config
	if err := json.Unmarshal(input, &cfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal MM configuration: %w", err)
	}
	cfg.Sanitize(nil, nil)
	sanitizedCfg, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("failed to sanitize MM configuration: %w", err)
	}
	return sanitizedCfg, nil
}

// CollectPlan returns the items to collect from an instance named like
// "proxy0", "app1", "agent0" or "coordinator". expandUser expands
// {{.Username}} in paths.
func CollectPlan(instance string, expandUser func(string) string) []CollectItem {
	var items []CollectItem
	file := func(src string, compress bool, modifier func([]byte) ([]byte, error)) {
		items = append(items, CollectItem{Instance: instance, Src: src, Compress: compress, Modifier: modifier})
	}

	switch {
	case strings.HasPrefix(instance, "proxy"):
		file("/var/log/nginx/error.log", true, nil)
		file("/etc/nginx/nginx.conf", false, nil)
		file("/etc/nginx/sites-enabled/mattermost", false, nil)
	case strings.HasPrefix(instance, "app"):
		file("/opt/mattermost/logs/mattermost.log", true, nil)
		file("/opt/mattermost/config/config.json", false, SanitizeMattermostConfig)
	case strings.HasPrefix(instance, "agent"):
		file(expandUser("/home/{{.Username}}/mattermost-load-test-ng/ltagent.log"), true, nil)
	case instance == "coordinator":
		file(expandUser("/home/{{.Username}}/mattermost-load-test-ng/ltcoordinator.log"), true, nil)
		file(expandUser("/home/{{.Username}}/mattermost-load-test-ng/config/config.json"), false, nil)
		file(expandUser("/home/{{.Username}}/mattermost-load-test-ng/config/coordinator.json"), false, nil)
		file(expandUser("/home/{{.Username}}/mattermost-load-test-ng/config/simplecontroller.json"), false, nil)
		file(expandUser("/home/{{.Username}}/mattermost-load-test-ng/config/simulcontroller.json"), false, nil)
		return items
	}
	items = append(items, CollectItem{Instance: instance, Cmd: "sudo dmesg", OutputName: "dmesg.out"})
	return items
}

// InstanceTargets maps the collect instance names to their connection IPs.
func InstanceTargets(out *terraform.Output) map[string]string {
	targets := map[string]string{}
	for i, inst := range out.Proxies {
		targets[fmt.Sprintf("proxy%d", i)] = inst.GetConnectionIP()
	}
	for i, inst := range out.Instances {
		targets[fmt.Sprintf("app%d", i)] = inst.GetConnectionIP()
	}
	for i, inst := range out.Agents {
		targets[fmt.Sprintf("agent%d", i)] = inst.GetConnectionIP()
		if i == 0 {
			targets["coordinator"] = inst.GetConnectionIP()
		}
	}
	return targets
}

// exportCollect streams the collect files of every instance into out under collect/.
func exportCollect(ctx context.Context, env *Env, out Output) error {
	targets := InstanceTargets(env.Output)
	if len(targets) == 0 {
		return errors.New("no instances to collect from")
	}

	names := make([]string, 0, len(targets))
	for name := range targets {
		names = append(names, name)
	}
	sort.Strings(names)

	var (
		mut  sync.Mutex
		errs []error
		wg   sync.WaitGroup
	)
	addErr := func(err error) {
		mut.Lock()
		errs = append(errs, err)
		mut.Unlock()
	}

	for _, name := range names {
		wg.Add(1)
		go func(name, ip string) {
			defer wg.Done()
			sshc, err := env.SSHAgent.NewClient(env.Output.AMIUser, ip)
			if err != nil {
				addErr(fmt.Errorf("%s: %w", name, err))
				return
			}
			defer sshc.Close()
			for _, item := range CollectPlan(name, env.T.ExpandWithUser) {
				if err := collectItem(ctx, sshc, item, out); err != nil {
					addErr(fmt.Errorf("%s: %w", name, err))
				}
			}
		}(name, targets[name])
	}
	wg.Wait()

	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

func collectItem(ctx context.Context, sshc *ssh.Client, item CollectItem, out Output) error {
	var cmd, objName string
	switch {
	case item.Cmd != "":
		cmd = item.Cmd
		objName = fmt.Sprintf("collect/%s_%s", item.Instance, item.OutputName)
	case item.Compress:
		cmd = "bash -o pipefail -c " + shellQuote(fmt.Sprintf("sudo cat '%s' | xz -2 -T4", item.Src))
		objName = fmt.Sprintf("collect/%s_%s.xz", item.Instance, filepath.Base(item.Src))
	default:
		cmd = fmt.Sprintf("sudo cat '%s'", item.Src)
		objName = fmt.Sprintf("collect/%s_%s", item.Instance, filepath.Base(item.Src))
	}

	if item.Modifier == nil {
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(sshc.RunStreamingContext(ctx, cmd, pw)) }()
		_, err := out.Put(ctx, objName, pr)
		pr.CloseWithError(errors.New("reader closed"))
		if err != nil {
			return err
		}
		mlog.Debug("collected file", mlog.String("object", objName))
		return nil
	}

	var buf bytes.Buffer
	if err := sshc.RunStreamingContext(ctx, cmd, &buf); err != nil {
		return fmt.Errorf("failed to read %s: %w", item.Src, err)
	}
	data, err := item.Modifier(buf.Bytes())
	if err != nil {
		return err
	}
	return putBytes(ctx, out, objName, data)
}
