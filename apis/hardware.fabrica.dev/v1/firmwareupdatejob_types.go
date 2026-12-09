// Copyright © 2025 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

package v1

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/openchami/fabrica/pkg/fabrica"
)

// DiscoverySpec defines OCI artifact discovery parameters.
type DiscoverySpec struct {
	HardwareModel string `json:"hardwareModel" yaml:"hardwareModel"`
	Version       string `json:"version" yaml:"version"`
}

// FirmwareUpdateJob represents a firmwareupdatejob resource
type FirmwareUpdateJob struct {
	APIVersion string                  `json:"apiVersion"`
	Kind       string                  `json:"kind"`
	Metadata   fabrica.Metadata        `json:"metadata"`
	Spec       FirmwareUpdateJobSpec   `json:"spec" validate:"required"`
	Status     FirmwareUpdateJobStatus `json:"status,omitempty"`
}

// FirmwareUpdateJobSpec defines the desired state of FirmwareUpdateJob
//
// SecretID is optional: when it is empty the credential is resolved from
// Credentials, from a secret stored under TargetAddress, or from the
// server-wide default. See pkg/credentials for the full resolution chain.
type FirmwareUpdateJobSpec struct {
	TargetAddress      string           `json:"targetAddress" validate:"required"`
	SecretID           string           `json:"secretID,omitempty"`
	Credentials        *CredentialsSpec `json:"credentials,omitempty" validate:"omitempty"`
	Discovery          *DiscoverySpec   `json:"discovery,omitempty"`
	Targets            []string         `json:"targets,omitempty" validate:"max=1,dive,required"`
	Component          string           `json:"component,omitempty"`
	ServerProxyAddress string           `json:"serverProxyAddress" validate:"required"`
	DryRun             bool             `json:"dryrun,omitempty"`
}

// FirmwareUpdateJobStatus defines the observed state of FirmwareUpdateJob
type FirmwareUpdateJobStatus struct {
	JobState          string     `json:"jobState,omitempty"`
	TaskID            string     `json:"taskID,omitempty"`
	ErrorDetail       string     `json:"errorDetail,omitempty"`
	Message           string     `json:"message,omitempty"`
	CurrentVersion    string     `json:"currentVersion,omitempty"`
	UpdateVersion     string     `json:"updateVersion,omitempty"`
	ResolvedVersion   string     `json:"-"`
	ResolvedDigest    string     `json:"resolvedDigest,omitempty"`
	ResolvedReference string     `json:"resolvedReference,omitempty"`
	PayloadFilename   string     `json:"payloadFilename,omitempty"`
	DeviceProfileID   string     `json:"deviceProfileID,omitempty"`
	Timeout           *time.Time `json:"timeout,omitempty"`
	// ResolvedSecretID and CredentialSource record which secret was selected and
	// which resolution rule selected it. Neither contains credential material.
	ResolvedSecretID string `json:"resolvedSecretID,omitempty"`
	CredentialSource string `json:"credentialSource,omitempty"`
}

// Validate implements custom validation logic for FirmwareUpdateJob
func (r *FirmwareUpdateJob) Validate(ctx context.Context) error {
	hasDiscovery := r.Spec.Discovery != nil

	if hasDiscovery {
		if strings.TrimSpace(r.Spec.Discovery.HardwareModel) == "" {
			return fmt.Errorf("spec.discovery.hardwareModel must be provided")
		}
		if strings.TrimSpace(r.Spec.Discovery.Version) == "" {
			return fmt.Errorf("spec.discovery.version must be provided")
		}
	}

	if !hasDiscovery && r.Status.ResolvedReference == "" {
		return fmt.Errorf("spec.discovery must be provided")
	}

	if err := r.Spec.Credentials.Validate("spec.credentials"); err != nil {
		return err
	}

	// Either Targets or Component must be provided
	if len(r.Spec.Targets) == 0 && r.Spec.Component == "" {
		return fmt.Errorf("spec.targets or spec.component must be provided")
	}
	if len(r.Spec.Targets) > 1 {
		return fmt.Errorf("spec.targets must contain exactly one firmware endpoint when provided")
	}

	// If Targets is provided, validate it
	if len(r.Spec.Targets) > 0 {
		for i, target := range r.Spec.Targets {
			if target == "" {
				return fmt.Errorf("spec.targets[%d] must not be empty", i)
			}
		}
	}

	return nil
}

// GetKind returns the kind of the resource
func (r *FirmwareUpdateJob) GetKind() string {
	return "FirmwareUpdateJob"
}

// GetName returns the name of the resource
func (r *FirmwareUpdateJob) GetName() string {
	return r.Metadata.Name
}

// GetUID returns the UID of the resource
func (r *FirmwareUpdateJob) GetUID() string {
	return r.Metadata.UID
}

// IsHub marks this as the hub/storage version
func (r *FirmwareUpdateJob) IsHub() {}
