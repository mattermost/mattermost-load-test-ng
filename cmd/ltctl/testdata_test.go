// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"

	"github.com/stretchr/testify/assert"
)

func TestPublicServerURL(t *testing.T) {
	newInstance := func(name, connType string) terraform.Instance {
		i := terraform.Instance{PublicDNS: name + ".public", PrivateDNS: name + ".private"}
		i.SetConnectionType(connType)
		return i
	}

	t.Run("app server", func(t *testing.T) {
		output := &terraform.Output{Instances: []terraform.Instance{newInstance("app0", "public")}}
		assert.Equal(t, "http://app0.public:8065", publicServerURL(output))
	})

	t.Run("proxy", func(t *testing.T) {
		output := &terraform.Output{
			Instances: []terraform.Instance{newInstance("app0", "public")},
			Proxies:   []terraform.Instance{newInstance("proxy0", "public")},
		}
		assert.Equal(t, "http://proxy0.public", publicServerURL(output))
	})

	t.Run("private connection", func(t *testing.T) {
		output := &terraform.Output{Proxies: []terraform.Instance{newInstance("proxy0", "private")}}
		assert.Equal(t, "http://proxy0.private", publicServerURL(output))
	})
}
