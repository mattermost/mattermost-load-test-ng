// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform/ssh"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// awsConfigSource returns the current AWS config. *terraform.Terraform implements it.
type awsConfigSource interface {
	GetAWSConfig() (aws.Config, error)
}

// refreshingProvider is an aws.CredentialsProvider that delegates every Retrieve
// to the current terraform AWS config. The CI role-refresh goroutine in the
// terraform package replaces the config's credentials periodically; clients
// built once (e.g. for a long multipart upload or a long pagination) would
// otherwise keep using the credentials they were created with.
type refreshingProvider struct {
	src awsConfigSource
}

func (p refreshingProvider) Retrieve(ctx context.Context) (aws.Credentials, error) {
	cfg, err := p.src.GetAWSConfig()
	if err != nil {
		return aws.Credentials{}, err
	}
	if cfg.Credentials == nil {
		return aws.Credentials{}, fmt.Errorf("no AWS credentials configured")
	}
	return cfg.Credentials.Retrieve(ctx)
}

// newAWSConfig returns an AWS config whose credentials always reflect the
// latest terraform credentials.
func newAWSConfig(src awsConfigSource) (aws.Config, error) {
	cfg, err := src.GetAWSConfig()
	if err != nil {
		return aws.Config{}, err
	}
	cfg.Credentials = refreshingProvider{src: src}
	return cfg, nil
}

// Env carries everything exporters need.
type Env struct {
	T            *terraform.Terraform
	DeploymentID string
	Config       *deployment.Config
	Output       *terraform.Output
	GenValues    terraform.GeneratedValues
	AWS          aws.Config
	SSHAgent     *ssh.ExtAgent
	Runs         []terraform.RunWindow
	Lifetime     Window
	Resources    Resources
	ExactCounts  bool

	warnMut  sync.Mutex
	warnings []string
}

// Warn records a warning to be included in the manifest.
func (e *Env) Warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	mlog.Warn(msg)
	e.warnMut.Lock()
	defer e.warnMut.Unlock()
	e.warnings = append(e.warnings, msg)
}

func (e *Env) getWarnings() []string {
	e.warnMut.Lock()
	defer e.warnMut.Unlock()
	return append([]string(nil), e.warnings...)
}

// metricsClient opens an SSH connection to the metrics instance.
func (e *Env) metricsClient() (*ssh.Client, error) {
	if !e.Output.HasMetrics() {
		return nil, fmt.Errorf("the deployment has no metrics instance")
	}
	if e.SSHAgent == nil {
		return nil, fmt.Errorf("no SSH agent available")
	}
	return e.SSHAgent.NewClient(e.Output.AMIUser, e.Output.MetricsServer.GetConnectionIP())
}

// collectResources gathers the AWS identifiers of the deployment's resources
// from the terraform output.
func collectResources(cfg *deployment.Config, out *terraform.Output, dbClusterID string) Resources {
	var res Resources
	addInstances := func(role string, instances ...terraform.Instance) {
		for _, inst := range instances {
			if inst.ID == "" {
				continue
			}
			ec2Inst := EC2Instance{ID: inst.ID, Name: inst.Tags.Name, Role: role}
			for _, dev := range inst.RootBlockDevice {
				if dev.VolumeID != "" {
					ec2Inst.VolumeIDs = append(ec2Inst.VolumeIDs, dev.VolumeID)
				}
			}
			res.EC2Instances = append(res.EC2Instances, ec2Inst)
		}
	}
	addInstances("app", out.Instances...)
	addInstances("agent", out.Agents...)
	addInstances("browser-agent", out.BrowserAgents...)
	addInstances("proxy", out.Proxies...)
	addInstances("job", out.JobServers...)
	if out.HasMetrics() {
		addInstances("metrics", out.MetricsServer)
	}
	if out.HasKeycloak() {
		addInstances("keycloak", out.KeycloakServer)
	}
	if out.HasOpenLDAP() {
		addInstances("openldap", out.OpenLDAPServer)
	}

	if out.HasDB() {
		res.DBCluster = out.DBCluster.ClusterIdentifier
		for _, inst := range out.DBCluster.Instances {
			res.DBInstances = append(res.DBInstances, DBInstance{
				Identifier:    inst.DBIdentifier,
				DBIResourceID: inst.DBIResourceID,
				Endpoint:      inst.Endpoint,
				Writer:        inst.IsWriter,
			})
		}
	}
	if res.DBCluster == "" && cfg.ExternalDBSettings.ClusterIdentifier != "" {
		res.DBCluster = cfg.ExternalDBSettings.ClusterIdentifier
	}
	if res.DBCluster == "" && dbClusterID != "" && out.HasDB() {
		res.DBCluster = dbClusterID
	}

	res.RedisCluster = out.RedisClusterID
	if out.HasElasticSearch() {
		res.ESDomain = out.ElasticSearchServer.DomainName
		if res.ESDomain == "" {
			res.ESDomain = cfg.ClusterName + "-es"
		}
	}
	return res
}

// enrichResources fills in identifiers that the terraform output does not have
// (older state files) by asking AWS, and returns the deployment lifetime: from
// the earliest EC2 launch / RDS creation time until now.
func enrichResources(ctx context.Context, cfg aws.Config, clusterName string, res *Resources, runs []terraform.RunWindow) (Window, error) {
	now := time.Now().UTC()
	earliest := now

	ec2Client := ec2.NewFromConfig(cfg)
	var instanceIDs []string
	for _, inst := range res.EC2Instances {
		instanceIDs = append(instanceIDs, inst.ID)
	}

	describeIn := &ec2.DescribeInstancesInput{}
	if len(instanceIDs) > 0 {
		describeIn.InstanceIds = instanceIDs
	} else {
		// Older terraform state without instance IDs: discover by tag.
		describeIn.Filters = []ec2types.Filter{{Name: aws.String("tag:ClusterName"), Values: []string{clusterName}}}
	}
	known := map[string]bool{}
	for _, inst := range res.EC2Instances {
		known[inst.ID] = true
	}
	paginator := ec2.NewDescribeInstancesPaginator(ec2Client, describeIn)
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return Window{}, fmt.Errorf("failed to describe EC2 instances: %w", err)
		}
		for _, r := range page.Reservations {
			for _, inst := range r.Instances {
				if inst.LaunchTime != nil && inst.LaunchTime.Before(earliest) {
					earliest = *inst.LaunchTime
				}
				id := aws.ToString(inst.InstanceId)
				if known[id] {
					continue
				}
				name := ""
				for _, tag := range inst.Tags {
					if aws.ToString(tag.Key) == "Name" {
						name = aws.ToString(tag.Value)
					}
				}
				ec2Inst := EC2Instance{ID: id, Name: name, Role: roleFromName(name)}
				for _, bdm := range inst.BlockDeviceMappings {
					if bdm.Ebs != nil && bdm.Ebs.VolumeId != nil {
						ec2Inst.VolumeIDs = append(ec2Inst.VolumeIDs, *bdm.Ebs.VolumeId)
					}
				}
				res.EC2Instances = append(res.EC2Instances, ec2Inst)
				known[id] = true
			}
		}
	}

	if res.DBCluster != "" {
		// Only instance creation times are used for the lifetime: an external
		// cluster may be much older than the deployment.
		rdsClient := rds.NewFromConfig(cfg)
		instances, err := rdsClient.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{
			Filters: []rdstypes.Filter{{Name: aws.String("db-cluster-id"), Values: []string{res.DBCluster}}},
		})
		if err != nil {
			return Window{}, fmt.Errorf("failed to describe DB instances: %w", err)
		}
		byID := map[string]int{}
		for i, inst := range res.DBInstances {
			byID[inst.Identifier] = i
		}
		for _, inst := range instances.DBInstances {
			id := aws.ToString(inst.DBInstanceIdentifier)
			if i, ok := byID[id]; ok {
				if res.DBInstances[i].DBIResourceID == "" {
					res.DBInstances[i].DBIResourceID = aws.ToString(inst.DbiResourceId)
				}
				res.DBInstances[i].MonitoringInterval = inst.MonitoringInterval
				if inst.InstanceCreateTime != nil && inst.InstanceCreateTime.Before(earliest) {
					earliest = *inst.InstanceCreateTime
				}
			} else if len(res.DBInstances) == 0 || strings.HasPrefix(id, clusterName+"-db-") {
				res.DBInstances = append(res.DBInstances, DBInstance{
					Identifier:         id,
					DBIResourceID:      aws.ToString(inst.DbiResourceId),
					Endpoint:           endpointAddress(inst.Endpoint),
					MonitoringInterval: inst.MonitoringInterval,
				})
				if inst.InstanceCreateTime != nil && inst.InstanceCreateTime.Before(earliest) {
					earliest = *inst.InstanceCreateTime
				}
			}
		}
	}

	if ident, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{}); err == nil {
		res.AccountID = aws.ToString(ident.Account)
	}

	for _, run := range runs {
		if run.Start.Before(earliest) {
			earliest = run.Start
		}
	}
	if earliest.Equal(now) {
		earliest = now.Add(-24 * time.Hour)
	}

	sort.Slice(res.EC2Instances, func(i, j int) bool { return res.EC2Instances[i].Name < res.EC2Instances[j].Name })
	return Window{Start: earliest.UTC().Add(-5 * time.Minute), End: now}, nil
}

func roleFromName(name string) string {
	for _, role := range []string{"app", "agent", "proxy", "metrics", "job", "keycloak", "openldap"} {
		if strings.Contains(name, "-"+role) {
			return role
		}
	}
	return "other"
}

func endpointAddress(ep *rdstypes.Endpoint) string {
	if ep == nil {
		return ""
	}
	return aws.ToString(ep.Address)
}
