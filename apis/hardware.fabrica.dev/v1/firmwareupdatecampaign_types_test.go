// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

package v1

import (
	"context"
	"encoding/json"
	"testing"
)

func TestFirmwareUpdateCampaignValidateUniversalDiscovery(t *testing.T) {
	repositoryOnly := &FirmwareUpdateCampaign{
		Spec: FirmwareUpdateCampaignSpec{
			ServerProxyAddress: "127.0.0.1",
			Discovery:          &DiscoverySpec{},
			Targets:            []FirmwareCampaignTarget{{TargetAddress: "10.0.0.1", SecretID: "bmc-secret"}},
		},
	}

	if err := repositoryOnly.Validate(context.Background()); err != nil {
		if got := err.Error(); got != "" {
			t.Fatalf("expected repository-only universal discovery to validate, got error: %v", err)
		}
	}
}

func TestFirmwareUpdateCampaignValidateOptionalDiscovery(t *testing.T) {
	for _, field := range []string{"", `,"discovery":null`, `,"discovery":{}`} {
		t.Run(field, func(t *testing.T) {
			var campaign FirmwareUpdateCampaign
			if err := json.Unmarshal([]byte(`{"spec":{"serverProxyAddress":"127.0.0.1","targets":[{"targetAddress":"10.0.0.1"}]`+field+`}}`), &campaign); err != nil {
				t.Fatal(err)
			}
			if err := campaign.Validate(context.Background()); err != nil {
				t.Fatalf("expected automatic discovery to validate: %v", err)
			}
		})
	}
}

func TestFirmwareUpdateCampaignComponentStillRequiresDiscovery(t *testing.T) {
	campaign := &FirmwareUpdateCampaign{Spec: FirmwareUpdateCampaignSpec{
		Component: "BMC",
		Targets:   []FirmwareCampaignTarget{{TargetAddress: "10.0.0.1"}},
	}}
	if err := campaign.Validate(context.Background()); err == nil || err.Error() != "spec.discovery.hardwareModel must be provided when spec.component is set" {
		t.Fatalf("expected missing hardwareModel validation error, got %v", err)
	}
}

func TestFirmwareUpdateCampaignValidateSemiTargetedRequiresDiscoveryFields(t *testing.T) {
	campaign := &FirmwareUpdateCampaign{
		Spec: FirmwareUpdateCampaignSpec{
			ServerProxyAddress: "127.0.0.1",
			Component:          "BMC",
			Discovery:          &DiscoverySpec{},
			Targets:            []FirmwareCampaignTarget{{TargetAddress: "10.0.0.1", SecretID: "bmc-secret"}},
		},
	}

	err := campaign.Validate(context.Background())
	if err == nil || err.Error() != "spec.discovery.hardwareModel must be provided when spec.component is set" {
		t.Fatalf("expected missing hardwareModel validation error, got %v", err)
	}
}
