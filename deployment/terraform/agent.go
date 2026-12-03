package terraform

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"text/template"

	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform/ssh"
	"github.com/mattermost/mattermost-load-test-ng/loadtest"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/browsercontroller"

	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

const dstUsersFilePath = "/home/{{.Username}}/users.txt"
const dstAgentTypeFilePath = "/home/{{.Username}}/" + deployment.AgentTypeFileName

func (t *Terraform) generateLoadtestAgentConfig() (*loadtest.Config, error) {
	cfg, err := loadtest.ReadConfig("")
	if err != nil {
		return nil, err
	}

	url := getServerURL(t.output, t.config)

	websocketScheme := "ws"
	if t.config.ServerScheme == "https" {
		websocketScheme = "wss"
	}

	cfg.ConnectionConfiguration.ServerURL = url
	cfg.ConnectionConfiguration.WebSocketURL = strings.Replace(url, t.config.ServerScheme+"://", websocketScheme+"://", 1)
	cfg.ConnectionConfiguration.AdminEmail = t.config.AdminEmail
	cfg.ConnectionConfiguration.AdminPassword = t.config.AdminPassword

	// With ExistingUsersOnly, the credentials are uploaded by ltctl deployment
	// test-data (see UploadUsersFile).
	if t.config.UsersFilePath != "" || cfg.UsersConfiguration.ExistingUsersOnly {
		cfg.UsersConfiguration.UsersFilePath = t.ExpandWithUser(dstUsersFilePath)
	}

	return cfg, nil
}

// splitUsers deals the user credentials round-robin into n lists, so that
// agents don't log in as the same users.
func splitUsers(lines []string, n int) [][]string {
	split := make([][]string, n)
	for i, line := range lines {
		split[i%n] = append(split[i%n], line)
	}
	return split
}

// UploadUsersFile splits the given user credentials (one "email password"
// per line) among the load-test agents of the deployment, and uploads each
// agent its share to the file read when UsersConfiguration.ExistingUsersOnly
// is set. It returns the number of credentials uploaded to each agent.
//
// Browser agents are skipped, since they don't support ExistingUsersOnly.
func (t *Terraform) UploadUsersFile(lines []string) ([]int, error) {
	if err := t.setOutput(); err != nil {
		return nil, err
	}
	if len(t.output.Agents) == 0 {
		return nil, errors.New("there are no agents to upload the users file to")
	}

	extAgent, err := ssh.NewAgent()
	if err != nil {
		return nil, err
	}

	split := splitUsers(lines, len(t.output.Agents))
	counts := make([]int, len(split))
	for i, agent := range t.output.Agents {
		sshc, err := extAgent.NewClient(t.Config().AWSAMIUser, agent.GetConnectionIP())
		if err != nil {
			return nil, fmt.Errorf("error creating ssh client for agent %s: %w", agent.Tags.Name, err)
		}
		err = uploadBatch(sshc, []uploadInfo{{
			srcData: strings.Join(split[i], "\n"),
			dstPath: t.ExpandWithUser(dstUsersFilePath),
			msg:     fmt.Sprintf("Uploading %d user credentials to agent %s", len(split[i]), agent.Tags.Name),
		}})
		sshc.Close()
		if err != nil {
			return nil, err
		}
		counts[i] = len(split[i])
	}
	return counts, nil
}

func (t *Terraform) configureAndRunAgents(extAgent *ssh.ExtAgent) error {
	var uploadBinary bool
	var packagePath string
	if strings.HasPrefix(t.config.LoadTestDownloadURL, filePrefix) {
		packagePath = strings.TrimPrefix(t.config.LoadTestDownloadURL, filePrefix)
		info, err := os.Stat(packagePath)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("load-test package path %s has to be a regular file", packagePath)
		}
		uploadBinary = true
	}

	commands := []string{
		// Stop and remove are joined with ; so the rm still runs on the first deploy when the services don't exist yet.
		// The services must be stopped before removing the directory to avoid a race condition with ltbrowserapi
		// writing to browser/node_modules, which causes rm to fail with "Directory not empty".
		"sudo systemctl stop ltapi ltbrowserapi 2>/dev/null; sudo rm -rf mattermost-load-test-ng*",
		"tar xzf tmp.tar.gz",
		"mv mattermost-load-test-ng* mattermost-load-test-ng",
		"rm tmp.tar.gz",
	}
	if !uploadBinary {
		commands = append([]string{"wget -O tmp.tar.gz " + t.config.LoadTestDownloadURL}, commands...)
	}

	// If UsersFilePath is present, split the user credentials among all the agents
	// (both server and browser agents), so that the logged in users don't clash
	totalAgentCount := len(t.output.Agents) + len(t.output.BrowserAgents)
	var splitFiles [][]string
	if t.config.UsersFilePath != "" {
		f, err := openUsersFile(t.config.UsersFilePath)
		if err != nil {
			return fmt.Errorf("error opening UsersFilePath %q: %w", t.config.UsersFilePath, err)
		}
		defer f.Close()
		var lines []string
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			lines = append(lines, scanner.Text())
		}
		if err := scanner.Err(); err != nil {
			return fmt.Errorf("error reading UsersFilePath %q: %w", t.config.UsersFilePath, err)
		}
		splitFiles = splitUsers(lines, totalAgentCount)
	}

	// Create combined list of all agents with type information
	type agentInfo struct {
		instance    Instance
		agentType   string
		index       int
		globalIndex int
	}

	// We read the local browsercontroller.json file, marshal it, and upload it to each browser agent below so
	// that ltbrowserapi has a valid config at startup. Thus, local browsercontroller.json config file is required
	// for browser load tests to work.
	var browserControllerConfig string
	if t.output.HasBrowserAgents() {
		bccfg, err := browsercontroller.ReadConfig("./config/browsercontroller.json")
		if err != nil {
			return fmt.Errorf("error reading browser controller config: %w", err)
		}
		data, err := json.MarshalIndent(bccfg, "", "  ")
		if err != nil {
			return fmt.Errorf("error marshaling browser controller config: %w", err)
		}
		browserControllerConfig = string(data)
	}

	allAgents := make([]agentInfo, 0, totalAgentCount)
	for i, agent := range t.output.Agents {
		allAgents = append(allAgents, agentInfo{instance: agent, agentType: deployment.AgentTypeServer, index: i, globalIndex: i})
	}
	for i, agent := range t.output.BrowserAgents {
		allAgents = append(allAgents, agentInfo{instance: agent, agentType: deployment.AgentTypeBrowser, index: i, globalIndex: i + len(t.output.Agents)})
	}

	wg := sync.WaitGroup{}
	var foundErr atomic.Bool

	for _, agentInfo := range allAgents {
		wg.Add(1)
		agentNumber := agentInfo.index
		globalIndex := agentInfo.globalIndex
		instance := agentInfo.instance
		agentType := agentInfo.agentType

		go func() {
			defer wg.Done()

			sshc, err := extAgent.NewClient(t.Config().AWSAMIUser, instance.GetConnectionIP())
			if err != nil {
				mlog.Error("error creating ssh client", mlog.Err(err), mlog.Int("agent", agentNumber), mlog.String("agent_type", agentType))
				foundErr.Store(true)
				return
			}
			mlog.Info("Configuring agent", mlog.String("ip", instance.GetConnectionIP()), mlog.Int("agent", agentNumber), mlog.String("agent_type", agentType))
			if uploadBinary {
				dstFilePath := t.ExpandWithUser("/home/{{.Username}}/tmp.tar.gz")
				mlog.Info("Uploading binary", mlog.String("file", packagePath), mlog.Int("agent", agentNumber))
				if out, err := sshc.UploadFile(packagePath, dstFilePath, false); err != nil {
					mlog.Error("error uploading file", mlog.String("path", packagePath), mlog.String("output", string(out)), mlog.Err(err), mlog.Int("agent", agentNumber))
					foundErr.Store(true)
					return
				}
			}

			cmd := strings.Join(commands, " && ")
			if out, err := sshc.RunCommand(cmd); err != nil {
				mlog.Error("error running command", mlog.Int("agent", agentNumber), mlog.String("output", string(out)), mlog.Err(err))
				foundErr.Store(true)
				return
			}

			tpl, err := template.New("").Parse(apiServiceFile)
			if err != nil {
				mlog.Error("could not parse agent service template", mlog.Err(err), mlog.Int("agent", agentNumber))
				foundErr.Store(true)
				return
			}

			tplVars := map[string]any{
				"blockProfileRate": t.config.PyroscopeSettings.BlockProfileRate,
				"execStart":        fmt.Sprintf(baseAPIServerCmd, t.Config().AWSAMIUser),
				"User":             t.Config().AWSAMIUser,
			}
			if t.config.EnableAgentFullLogs {
				tplVars["execStart"] = fmt.Sprintf("/bin/bash -c '%s &>> %s'", fmt.Sprintf(baseAPIServerCmd, t.Config().AWSAMIUser), t.ExpandWithUser("/home/{{.Username}}/ltapi.log"))
			}
			buf := bytes.NewBufferString("")
			tpl.Execute(buf, tplVars)

			tpl, err = template.New("").Parse(browserAPIServiceFile)
			if err != nil {
				mlog.Error("could not parse agent service template", mlog.Err(err), mlog.Int("agent", agentNumber))
				foundErr.Store(true)
				return
			}

			tplVars = map[string]any{
				"execStart": fmt.Sprintf(baseBrowserAPIServerCmd, t.Config().AWSAMIUser, t.Config().AWSAMIUser),
				"User":      t.Config().AWSAMIUser,
			}
			browserBuf := bytes.NewBufferString("")
			tpl.Execute(browserBuf, tplVars)

			otelcolConfig, err := renderAgentOtelcolConfig(instance.Tags.Name, t.output.MetricsServer.GetConnectionIP(), t.Config().AWSAMIUser)
			if err != nil {
				mlog.Error("unable to render otelcol config", mlog.Int("agent", agentNumber), mlog.Err(err))
				foundErr.Store(true)
				return
			}

			otelcolConfigFile, err := fillConfigTemplate(otelcolConfig, map[string]any{
				"User": t.Config().AWSAMIUser,
			})
			if err != nil {
				mlog.Error("unable to render otelcol config", mlog.Int("agent", agentNumber), mlog.Err(err))
				foundErr.Store(true)
				return
			}

			batch := []uploadInfo{
				{srcData: strings.TrimPrefix(buf.String(), "\n"), dstPath: "/lib/systemd/system/ltapi.service", msg: "Uploading load-test api service file"},
				{srcData: strings.TrimPrefix(browserBuf.String(), "\n"), dstPath: "/lib/systemd/system/ltbrowserapi.service", msg: "Uploading load-test browser api service file"},
				{srcData: strings.TrimPrefix(clientSysctlConfig, "\n"), dstPath: "/etc/sysctl.conf"},
				{srcData: strings.TrimPrefix(limitsConfig, "\n"), dstPath: "/etc/security/limits.conf"},
				{srcData: strings.TrimSpace(otelcolConfigFile), dstPath: "/etc/otelcol-contrib/config.yaml"},
				{srcData: agentType, dstPath: t.ExpandWithUser(dstAgentTypeFilePath), msg: "Uploading agent type file"},
			}

			if t.config.UsersFilePath != "" {
				batch = append(batch, uploadInfo{srcData: strings.Join(splitFiles[globalIndex], "\n"), dstPath: t.ExpandWithUser(dstUsersFilePath), msg: "Uploading list of users credentials"})
			}

			// Upload the browsercontroller.json to the browser agent instance.
			if agentType == deployment.AgentTypeBrowser {
				batch = append(batch, uploadInfo{
					srcData: browserControllerConfig,
					dstPath: t.ExpandWithUser("/home/{{.Username}}/mattermost-load-test-ng/config/browsercontroller.json"),
					msg:     "Uploading browsercontroller.json",
				})
			}

			// If SiteURL is set, update /etc/hosts to point to the correct IP
			if t.config.SiteURL != "" {
				appHostsFile, err := t.getAppHostsFile(agentNumber)
				if err != nil {
					mlog.Error("error getting output", mlog.Err(err), mlog.Int("agent", agentNumber))
					foundErr.Store(true)
					return
				}

				batch = append(batch, uploadInfo{srcData: appHostsFile, dstPath: "/etc/hosts", msg: "Updating /etc/hosts to point to the correct IP"})
			}

			if err := uploadBatch(sshc, batch); err != nil {
				mlog.Error("error uploading batch", mlog.Err(err), mlog.Int("agent", agentNumber))
				foundErr.Store(true)
				return
			}

			cmd = "sudo systemctl restart otelcol-contrib && sudo systemctl restart prometheus-node-exporter"
			if out, err := sshc.RunCommand(cmd); err != nil {
				mlog.Error("error running ssh command", mlog.Int("agent", agentNumber), mlog.String("cmd", cmd), mlog.String("out", string(out)), mlog.Err(err))
				foundErr.Store(true)
				return
			}

			if out, err := sshc.RunCommand("sudo sysctl -p"); err != nil {
				mlog.Error("error running sysctl", mlog.String("output", string(out)), mlog.Err(err), mlog.Int("agent", agentNumber))
				foundErr.Store(true)
				return
			}

			mlog.Info("Starting load-test api server", mlog.Int("agent", agentNumber))
			if out, err := sshc.RunCommand("sudo systemctl daemon-reload && sudo systemctl restart ltapi"); err != nil {
				mlog.Error("error starting load-test api server", mlog.String("output", string(out)), mlog.Err(err), mlog.Int("agent", agentNumber))
				foundErr.Store(true)
				return
			}

			mlog.Info("Starting load-test browser api server", mlog.Int("agent", agentNumber))
			if out, err := sshc.RunCommand("sudo systemctl daemon-reload && sudo systemctl restart ltbrowserapi"); err != nil {
				mlog.Error("error starting load-test api server", mlog.String("output", string(out)), mlog.Err(err), mlog.Int("agent", agentNumber))
				foundErr.Store(true)
				return
			}
		}()
	}

	wg.Wait()

	if foundErr.Load() {
		return errors.New("error configuring agents, check above logs for more information")
	}

	return nil
}

func (t *Terraform) initLoadtest(extAgent *ssh.ExtAgent, initData bool) error {
	if len(t.output.Agents) == 0 {
		return errors.New("there are no agents to initialize load-test")
	}
	ip := t.output.Agents[0].GetConnectionIP()
	sshc, err := extAgent.NewClient(t.Config().AWSAMIUser, ip)
	if err != nil {
		return err
	}
	mlog.Info("Generating load-test config")
	cfg, err := t.generateLoadtestAgentConfig()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	dstPath := t.ExpandWithUser("/home/{{.Username}}/mattermost-load-test-ng/config/config.json")
	mlog.Info("Uploading updated config file")
	if out, err := sshc.Upload(bytes.NewReader(data), dstPath, false); err != nil {
		return fmt.Errorf("error uploading file, output: %q: %w", out, err)
	}

	if initData && t.config.TerraformDBSettings.ClusterIdentifier == "" {
		mlog.Info("Populating initial data for load-test", mlog.String("agent", ip))
		cmd := fmt.Sprintf("cd mattermost-load-test-ng && ./bin/ltagent init --user-prefix '%s' --server-url 'http://%s:8065'",
			t.output.Agents[0].Tags.Name, t.output.Instances[0].GetConnectionIP())
		if out, err := sshc.RunCommand(cmd); err != nil {
			// TODO: make this fully atomic. See MM-23998.
			// ltagent init should drop teams and channels before creating them.
			// This needs additional delete actions to be added.
			if strings.Contains(string(out), "with that name already exists") {
				return nil
			}
			return fmt.Errorf("error running ssh command, output: %q, error: %w", out, err)
		}
	}

	return nil
}

func (t *Terraform) getAppHostsFile(index int) (string, error) {
	output, err := t.Output()
	if err != nil {
		return "", err
	}

	// The new entry in /etc/hosts will make SiteURL point to:
	// - The first instance's IP if there's a single app node
	// - The IP of one of the proxy nodes if there's more than one app node
	proxyHost := ""
	if output.HasProxy() {
		// This allows a bare-bones multi-proxy setup
		// where we simply round-robin between the proxy nodes amongst the agents.
		// Not a perfect solution, because ideally we would have used
		// a dedicated DNS service (like Route53), but it works for now.
		proxyIndex := index % len(output.Proxies)
		proxyHost += fmt.Sprintf("%s %s\n", output.Proxies[proxyIndex].GetConnectionIP(), t.config.SiteURL)
	} else {
		proxyHost = fmt.Sprintf("%s %s\n", output.Instances[0].GetConnectionIP(), t.config.SiteURL)
	}

	return fmt.Sprintf(appHosts, proxyHost), nil
}

// openUsersFile opens a users credentials file for reading.
// It supports local files (prefixed with "file://") and remote files (http:// or https://).
func openUsersFile(path string) (io.ReadCloser, error) {
	if strings.HasPrefix(path, "https://") || strings.HasPrefix(path, "http://") {
		resp, err := http.Get(path)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
		}
		return resp.Body, nil
	}
	return os.Open(strings.TrimPrefix(path, filePrefix))
}
