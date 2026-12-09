package reconcilers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	_ "github.com/mattn/go-sqlite3"
	"github.com/openchami/fabrica/pkg/fabrica"
	"github.com/openchami/fabrica/pkg/resource"
	v1 "github.com/user/firmware-updater/apis/hardware.fabrica.dev/v1"
	"github.com/user/firmware-updater/internal/storage"
	"github.com/user/firmware-updater/internal/storage/ent"
	"github.com/user/firmware-updater/internal/storage/ent/migrate"
	"github.com/user/firmware-updater/pkg/deviceProfiles"
)

func TestSummarizeCampaignJobsCountsChildJobs(t *testing.T) {
	jobs := map[string]*v1.FirmwareUpdateJob{
		"10.0.0.1|bmc": {
			Metadata: v1.FirmwareUpdateJob{}.Metadata,
			Spec:     v1.FirmwareUpdateJobSpec{TargetAddress: "10.0.0.1", Targets: []string{"/redfish/v1/UpdateService/FirmwareInventory/BMC"}},
			Status:   v1.FirmwareUpdateJobStatus{JobState: v1.CampaignStateCompleted, Message: "already at the requested version", CurrentVersion: "1.2.3"},
		},
		"10.0.0.1|bios": {
			Metadata: v1.FirmwareUpdateJob{}.Metadata,
			Spec:     v1.FirmwareUpdateJobSpec{TargetAddress: "10.0.0.1"},
			Status:   v1.FirmwareUpdateJobStatus{JobState: v1.CampaignStateFailed},
		},
		"10.0.0.2|bmc": {
			Metadata: v1.FirmwareUpdateJob{}.Metadata,
			Spec:     v1.FirmwareUpdateJobSpec{TargetAddress: "10.0.0.2"},
			Status:   v1.FirmwareUpdateJobStatus{JobState: "Resolving"},
		},
	}

	summary, childJobs := summarizeCampaignJobs(jobs)
	if summary.Total != 3 {
		t.Fatalf("expected total child jobs to be 3, got %d", summary.Total)
	}
	if summary.Completed != 1 || summary.Failed != 1 || summary.Pending != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if len(childJobs) != 3 {
		t.Fatalf("expected 3 child jobs, got %d", len(childJobs))
	}
	var completedChild *v1.CampaignChildJob
	for index := range childJobs {
		if childJobs[index].JobState == v1.CampaignStateCompleted {
			completedChild = &childJobs[index]
			break
		}
	}
	if completedChild == nil {
		t.Fatal("expected a completed child job")
	}
	if completedChild.Target != "/redfish/v1/UpdateService/FirmwareInventory/BMC" {
		t.Fatalf("expected Redfish target in child job, got %q", completedChild.Target)
	}
	if completedChild.Message != "already at the requested version" {
		t.Fatalf("expected child job message, got %q", completedChild.Message)
	}
	if completedChild.CurrentVersion != "1.2.3" {
		t.Fatalf("expected current version in child job, got %q", completedChild.CurrentVersion)
	}
}

func TestDeriveCampaignStateCompletedWithErrors(t *testing.T) {
	state := deriveCampaignState(v1.CampaignSummary{Total: 2, Completed: 1, Failed: 1})
	if state != v1.CampaignStateCompletedWithErrors {
		t.Fatalf("expected CompletedWithErrors, got %s", state)
	}
}

func TestTokenizeHardwareHintExtractsModelPrefix(t *testing.T) {
	tokens := tokenizeHardwareHint("/redfish/v1/Systems/x9000c3s7b1")
	found := false
	for _, token := range tokens {
		if token == "x9000" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected tokenized hardware hints to include model prefix x9000, got %v", tokens)
	}
}

func TestCollectHardwareHintsIncludesTargetAddressTokens(t *testing.T) {
	hints := collectHardwareHints("x9000c3s7b1", map[string]interface{}{
		"Id":          "BMC",
		"Name":        "BMC",
		"Description": "Baseboard Management Controller",
		"SoftwareId":  "nc:*:*:*",
	})

	for _, expected := range []string{"bmc", "x9000c3s7b1", "x9000"} {
		found := false
		for _, hint := range hints {
			if hint == expected {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected hardware hints %v to include %q", hints, expected)
		}
	}
}

func TestCampaignJobIsActive(t *testing.T) {
	tests := []struct {
		name     string
		job      *v1.FirmwareUpdateJob
		expected bool
	}{
		{
			name:     "nil job is not active",
			job:      nil,
			expected: false,
		},
		{
			name: "empty state is active",
			job: &v1.FirmwareUpdateJob{
				Status: v1.FirmwareUpdateJobStatus{JobState: ""},
			},
			expected: true,
		},
		{
			name: "in-progress state is active",
			job: &v1.FirmwareUpdateJob{
				Status: v1.FirmwareUpdateJobStatus{JobState: v1.CampaignStateInProgress},
			},
			expected: true,
		},
		{
			name: "completed state is not active",
			job: &v1.FirmwareUpdateJob{
				Status: v1.FirmwareUpdateJobStatus{JobState: v1.CampaignStateCompleted},
			},
			expected: false,
		},
		{
			name: "failed state is not active",
			job: &v1.FirmwareUpdateJob{
				Status: v1.FirmwareUpdateJobStatus{JobState: v1.CampaignStateFailed},
			},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if actual := campaignJobIsActive(tt.job); actual != tt.expected {
				t.Fatalf("expected %t, got %t", tt.expected, actual)
			}
		})
	}
}

func TestBuildActiveCampaignTargets(t *testing.T) {
	jobs := map[string]*v1.FirmwareUpdateJob{
		"10.0.0.1|bmc": {
			Metadata: fabrica.Metadata{Annotations: map[string]string{v1.CampaignTargetAnnotation: "10.0.0.1"}},
			Status:   v1.FirmwareUpdateJobStatus{JobState: v1.CampaignStateInProgress},
		},
		"10.0.0.1|bios": {
			Metadata: fabrica.Metadata{Annotations: map[string]string{v1.CampaignTargetAnnotation: "10.0.0.1"}},
			Status:   v1.FirmwareUpdateJobStatus{JobState: v1.CampaignStateCompleted},
		},
		"10.0.0.2|bmc": {
			Metadata: fabrica.Metadata{Annotations: map[string]string{v1.CampaignTargetAnnotation: "10.0.0.2"}},
			Status:   v1.FirmwareUpdateJobStatus{JobState: v1.CampaignStateFailed},
		},
		"10.0.0.3|bmc": {
			Metadata: fabrica.Metadata{Annotations: map[string]string{v1.CampaignTargetAnnotation: "10.0.0.3"}},
			Status:   v1.FirmwareUpdateJobStatus{JobState: ""},
		},
	}

	activeTargets := buildActiveCampaignTargets(jobs)
	if !activeTargets["10.0.0.1"] {
		t.Fatalf("expected target 10.0.0.1 to be active")
	}
	if !activeTargets["10.0.0.3"] {
		t.Fatalf("expected target 10.0.0.3 to be active")
	}
	if activeTargets["10.0.0.2"] {
		t.Fatalf("expected target 10.0.0.2 to be inactive")
	}
	if len(activeTargets) != 2 {
		t.Fatalf("expected exactly 2 active targets, got %d", len(activeTargets))
	}
}

func TestDesiredCampaignJobs_SkipsActiveTargetsBeforeEvaluation(t *testing.T) {
	reconciler := &FirmwareUpdateCampaignReconciler{}
	campaign := &v1.FirmwareUpdateCampaign{
		APIVersion: "hardware.fabrica.dev/v1",
		Kind:       "FirmwareUpdateCampaign",
		Metadata: fabrica.Metadata{
			Name: "campaign-a",
			UID:  "campaign-a-uid",
		},
		Spec: v1.FirmwareUpdateCampaignSpec{
			Component: "BMC",
			Discovery: &v1.DiscoverySpec{HardwareModel: "model", Version: "latest"},
			Targets: []v1.FirmwareCampaignTarget{
				{TargetAddress: "10.0.0.10", SecretID: "secret-a"},
				{TargetAddress: "10.0.0.11", SecretID: "secret-b"},
			},
		},
	}

	jobsByKey := map[string]*v1.FirmwareUpdateJob{
		"10.0.0.10": {Spec: v1.FirmwareUpdateJobSpec{TargetAddress: "10.0.0.10"}},
	}
	desired, err := reconciler.desiredCampaignJobs(context.Background(), campaign, jobsByKey)
	if err != nil {
		t.Fatalf("desiredCampaignJobs failed: %v", err)
	}
	if len(desired) != 1 {
		t.Fatalf("expected one desired child job for inactive target, got %d", len(desired))
	}
	if desired[0].job.Spec.TargetAddress != "10.0.0.11" {
		t.Fatalf("expected desired child job for inactive target 10.0.0.11, got %q", desired[0].job.Spec.TargetAddress)
	}
}

func TestCollectCampaignErrorsDeduplicatesAcrossReconciles(t *testing.T) {
	campaign := &v1.FirmwareUpdateCampaign{
		Status: v1.FirmwareUpdateCampaignStatus{
			Errors: []string{"previous error"},
			ChildJobs: []v1.CampaignChildJob{
				{ErrorDetail: "credential error"},
				{ErrorDetail: "credential error"},
				{ErrorDetail: "previous error"},
				{},
				{ErrorDetail: "another error"},
			},
		},
	}
	collectCampaignErrors(campaign)
	collectCampaignErrors(campaign)
	if want := []string{"previous error", "credential error", "another error"}; !slices.Equal(campaign.Status.Errors, want) {
		t.Fatalf("expected unique errors %v, got %v", want, campaign.Status.Errors)
	}

	raw, err := json.Marshal(campaign.Status)
	if err != nil {
		t.Fatal(err)
	}
	var status v1.FirmwareUpdateCampaignStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(status.Errors, campaign.Status.Errors) || !strings.Contains(string(raw), `"errors":["previous error","credential error","another error"]`) {
		t.Fatalf("expected errors to serialize as an array of strings, got %s", raw)
	}
}

func TestReconcileCampaignContinuesAfterCredentialErrors(t *testing.T) {
	ensureTestSecretStore(t)
	ctx := context.Background()
	client, cleanup := setupReconcilerTestStorageClient(t)
	defer cleanup()
	reconciler := NewDefaultFirmwareUpdateCampaignReconciler(client, nil)
	campaign := &v1.FirmwareUpdateCampaign{
		APIVersion: "hardware.fabrica.dev/v1",
		Kind:       "FirmwareUpdateCampaign",
		Metadata:   fabrica.Metadata{Name: "credential-errors", UID: t.Name()},
		Spec: v1.FirmwareUpdateCampaignSpec{
			ServerProxyAddress: "127.0.0.1",
			Targets: []v1.FirmwareCampaignTarget{
				{TargetAddress: "10.0.0.1", SecretID: "missing-secret"},
				{TargetAddress: "10.0.0.2", SecretID: "blank-secret"},
				{TargetAddress: "10.0.0.3", SecretID: "test-secret"},
			},
		},
	}

	t.Cleanup(func() { forgetCampaignDiscoveryPlans(campaign.Metadata.UID) })
	goodTarget := campaign.Spec.Targets[2]
	storeCampaignDiscoveryPlan(campaignDiscoveryCacheKey(campaign, goodTarget), []discoveredComponentUpdate{
		{Identifier: "BMC", TargetURI: "/inventory/BMC", OCIReference: "registry.example.com/firmware/bmc:v2"},
		{Identifier: "BIOS", TargetURI: "/inventory/BIOS", OCIReference: "registry.example.com/firmware/bios:v2"},
	})
	for pass := 0; pass < 3; pass++ {
		if err := reconciler.reconcileFirmwareUpdateCampaign(ctx, campaign); err != nil {
			t.Fatalf("pass %d: credential errors should not stop reconciliation: %v", pass, err)
		}
		if len(campaign.Status.Errors) != 2 || campaign.Status.Summary.Failed != 2 {
			t.Fatalf("pass %d: expected two unique credential errors and failed targets, got %+v", pass, campaign.Status)
		}
		if campaign.Status.CampaignState != v1.CampaignStateInProgress {
			t.Fatalf("pass %d: expected healthy target to keep progressing, got %+v", pass, campaign.Status)
		}
		jobs, err := reconciler.listCampaignJobs(ctx, campaign.Metadata.UID)
		if err != nil {
			t.Fatal(err)
		}
		if len(jobs) != 3 {
			t.Fatalf("expected two failed targets and one active component, got %d jobs", len(jobs))
		}
	}
	for _, text := range []string{"not present in the secret store", "non-empty username and password"} {
		if !strings.Contains(strings.Join(campaign.Status.Errors, "\n"), text) {
			t.Fatalf("expected actionable credential error %q in %v", text, campaign.Status.Errors)
		}
	}

	// Round-trip the campaign between passes, as happens after a server restart.
	encoded, err := json.Marshal(campaign)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, campaign); err != nil {
		t.Fatal(err)
	}
	for pass := 0; pass < 2; pass++ {
		jobs, err := reconciler.listCampaignJobs(ctx, campaign.Metadata.UID)
		if err != nil {
			t.Fatal(err)
		}
		for _, job := range jobs {
			if campaignJobIsActive(job) {
				job.Status.JobState = v1.CampaignStateCompleted
				if err := client.Update(ctx, job); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := reconciler.reconcileFirmwareUpdateCampaign(ctx, campaign); err != nil {
			t.Fatal(err)
		}
	}
	if campaign.Status.CampaignState != v1.CampaignStateCompletedWithErrors || campaign.Status.Summary.Completed != 2 || len(campaign.Status.Errors) != 2 {
		t.Fatalf("expected healthy components to complete without duplicate errors, got %+v", campaign.Status)
	}
	if err := reconciler.reconcileFirmwareUpdateCampaign(ctx, campaign); err != nil {
		t.Fatal(err)
	}
	if len(campaign.Status.Errors) != 2 || campaign.Status.Summary.Total != 4 {
		t.Fatalf("expected settled campaign to retain errors and child jobs, got %+v", campaign.Status)
	}
}

func TestReconcileCampaignAllTargetsHaveCredentialErrors(t *testing.T) {
	ensureTestSecretStore(t)
	client, cleanup := setupReconcilerTestStorageClient(t)
	defer cleanup()
	reconciler := NewDefaultFirmwareUpdateCampaignReconciler(client, nil)
	campaign := &v1.FirmwareUpdateCampaign{
		Metadata: fabrica.Metadata{Name: "all-credentials-fail", UID: t.Name()},
		Spec: v1.FirmwareUpdateCampaignSpec{
			Discovery: &v1.DiscoverySpec{},
			Targets: []v1.FirmwareCampaignTarget{
				{TargetAddress: "10.0.0.1", SecretID: "missing-secret"},
				{TargetAddress: "10.0.0.2", SecretID: "missing-secret"},
			},
		},
	}
	for pass := 0; pass < 2; pass++ {
		if err := reconciler.reconcileFirmwareUpdateCampaign(context.Background(), campaign); err != nil {
			t.Fatal(err)
		}
		if campaign.Status.CampaignState != v1.CampaignStateFailed || campaign.Status.Summary.Failed != 2 || len(campaign.Status.Errors) != 2 {
			t.Fatalf("expected all failed targets to be accounted for without duplicates, got %+v", campaign.Status)
		}
	}
}

func TestDesiredCampaignJobsPropagatesCancellation(t *testing.T) {
	ensureTestSecretStore(t)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	campaign := &v1.FirmwareUpdateCampaign{
		Spec: v1.FirmwareUpdateCampaignSpec{
			Discovery: &v1.DiscoverySpec{},
			Targets:   []v1.FirmwareCampaignTarget{{TargetAddress: "10.0.0.1", SecretID: "missing-secret"}},
		},
	}
	reconciler := &FirmwareUpdateCampaignReconciler{}
	if _, err := reconciler.desiredCampaignJobs(ctx, campaign, nil); err != context.DeadlineExceeded {
		t.Fatalf("expected cancellation to propagate, got %v", err)
	}
}

func TestReconcileCampaignContinuesAfterRedfishDiscoveryErrors(t *testing.T) {
	ensureTestSecretStore(t)
	for _, scenario := range []struct {
		name          string
		profile       bool
		probeStatus   int
		timeoutMember bool
		wantError     string
	}{
		{name: "missing profile", wantError: "no device profile matched"},
		{name: "profile communication failure", profile: true, probeStatus: http.StatusServiceUnavailable, wantError: "issue communicating with node"},
		{name: "inventory member timeout", profile: true, timeoutMember: true, wantError: "issue communicating with node"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const member = "/redfish/v1/UpdateService/FirmwareInventory/BMC"
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/identity":
					if scenario.probeStatus != 0 {
						w.WriteHeader(scenario.probeStatus)
						return
					}
					_, _ = w.Write([]byte(`{"Manufacturer":"Test","Model":"TestNode"}`))
				case "/redfish/v1/UpdateService/FirmwareInventory":
					_, _ = fmt.Fprintf(w, `{"Members":[{"@odata.id":%q}]}`, member)
				case member:
					if scenario.timeoutMember {
						<-r.Context().Done()
						return
					}
					_, _ = w.Write([]byte(`{"Id":"BMC","Version":"1.0.0"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			previousRegistry := deviceProfiles.Global
			deviceProfiles.Global = deviceProfiles.NewRegistry()
			t.Cleanup(func() { deviceProfiles.Global = previousRegistry })
			if scenario.profile {
				deviceProfiles.Global.Upsert(v1.DeviceProfile{Spec: v1.DeviceProfileSpec{
					ProfileID: "test", Enabled: true,
					Verification:     v1.VerificationSpec{Path: "/identity", Field: "Model"},
					ManufacturerPath: "/identity", ManufacturerField: "Manufacturer",
					ModelPath: "/identity", ModelField: "Model",
				}})
			}
			previousTimeout := getRedfishHTTPTimeout()
			SetRedfishHTTPTimeout(100 * time.Millisecond)
			t.Cleanup(func() { SetRedfishHTTPTimeout(previousTimeout) })
			client, cleanup := setupReconcilerTestStorageClient(t)
			defer cleanup()
			reconciler := NewDefaultFirmwareUpdateCampaignReconciler(client, nil)
			badAddress := strings.TrimPrefix(server.URL, "https://")
			campaign := &v1.FirmwareUpdateCampaign{
				Metadata: fabrica.Metadata{Name: "discovery-errors", UID: t.Name()},
				Spec: v1.FirmwareUpdateCampaignSpec{
					Discovery: &v1.DiscoverySpec{},
					Targets: []v1.FirmwareCampaignTarget{
						{TargetAddress: badAddress, SecretID: "test-secret"},
						{TargetAddress: "healthy-node", SecretID: "test-secret"},
					},
				},
			}
			t.Cleanup(func() { forgetCampaignDiscoveryPlans(campaign.Metadata.UID) })
			storeCampaignDiscoveryPlan(campaignDiscoveryCacheKey(campaign, campaign.Spec.Targets[1]), []discoveredComponentUpdate{
				{Identifier: "BMC", TargetURI: member, AlreadyAtRequestedVersion: true},
			})
			for pass := 0; pass < 2; pass++ {
				if err := reconciler.reconcileFirmwareUpdateCampaign(context.Background(), campaign); err != nil {
					t.Fatal(err)
				}
				if campaign.Status.CampaignState != v1.CampaignStateCompletedWithErrors ||
					campaign.Status.Summary.Failed != 1 || campaign.Status.Summary.Completed != 1 ||
					len(campaign.Status.Errors) != 1 {
					t.Fatalf("expected failed node and completed healthy node, got %+v", campaign.Status)
				}
				detail := campaign.Status.Errors[0]
				if !strings.Contains(detail, scenario.wantError) || !strings.Contains(detail, badAddress) {
					t.Fatalf("expected actionable node error %q, got %q", scenario.wantError, detail)
				}
				if scenario.timeoutMember && strings.Contains(detail, "firmware image not found") {
					t.Fatalf("timeout must not be reported as missing firmware: %s", detail)
				}
				raw, err := json.Marshal(campaign.Status)
				if err != nil {
					t.Fatal(err)
				}
				var status v1.FirmwareUpdateCampaignStatus
				if err := json.Unmarshal(raw, &status); err != nil {
					t.Fatal(err)
				}
				if len(status.Errors) != 1 || status.Errors[0] != detail || len(status.ChildJobs) != 2 {
					t.Fatalf("expected errors and both nodes in campaign payload: %s", raw)
				}
			}
		})
	}
}

func TestDiscoverInventoryComponentsSkipsOnlyMissingMembers(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/redfish/v1/UpdateService/FirmwareInventory":
					_, _ = w.Write([]byte(`{"Members":[{"@odata.id":"/missing"},{"@odata.id":"/BMC"}]}`))
				case "/missing":
					w.WriteHeader(status)
				case "/BMC":
					_, _ = w.Write([]byte(`{"Id":"BMC","Version":"1.0.0"}`))
				}
			}))
			defer server.Close()
			components, err := discoverInventoryComponents(context.Background(), strings.TrimPrefix(server.URL, "https://"), "u", "p")
			if status == http.StatusNotFound {
				if err != nil || len(components) != 1 || components[0].Identifier != "BMC" {
					t.Fatalf("expected discovery past 404, got %+v, %v", components, err)
				}
			} else if err == nil || len(components) != 0 || !strings.Contains(err.Error(), "issue communicating with node") {
				t.Fatalf("expected communication error, not partial inventory: %+v, %v", components, err)
			}
		})
	}
}

func TestCampaignToChildJob_PropagatesDryRun(t *testing.T) {
	campaign := &v1.FirmwareUpdateCampaign{
		APIVersion: "hardware.fabrica.dev/v1",
		Kind:       "FirmwareUpdateCampaign",
		Metadata: fabrica.Metadata{
			Name: "campaign-a",
			UID:  "campaign-a-uid",
		},
		Spec: v1.FirmwareUpdateCampaignSpec{
			ServerProxyAddress: "127.0.0.1",
			Component:          "BMC",
			DryRun:             true,
		},
	}
	target := v1.FirmwareCampaignTarget{TargetAddress: "10.0.0.10", SecretID: "secret-a"}

	child := campaignToChildJob(campaign, target, "10.0.0.10", strPtr("registry.example.com/fw/image:v1"), nil, "BMC", nil)
	if !child.Spec.DryRun {
		t.Fatalf("expected child job dryrun to be true when campaign dryrun is true")
	}
}

func TestApplyDiscoveredComponentStatus(t *testing.T) {
	completed := &v1.FirmwareUpdateJob{}
	applyDiscoveredComponentStatus(completed, discoveredComponentUpdate{AlreadyAtRequestedVersion: true, CurrentVersion: "1.2.3"})
	if completed.Status.JobState != v1.CampaignStateCompleted || completed.Status.Message != "already at the requested version" {
		t.Fatalf("expected completed already-current job, got %+v", completed.Status)
	}
	if completed.Status.CurrentVersion != "1.2.3" || completed.Status.UpdateVersion != "" {
		t.Fatalf("expected only Redfish version for completed job, got %+v", completed.Status)
	}

	update := &v1.FirmwareUpdateJob{}
	applyDiscoveredComponentStatus(update, discoveredComponentUpdate{CurrentVersion: "1.2.3", UpdateVersion: "1.2.4 build 7"})
	if update.Status.CurrentVersion != "1.2.3" || update.Status.UpdateVersion != "1.2.4 build 7" || update.Status.ResolvedVersion != "1.2.4 build 7" {
		t.Fatalf("expected Redfish and repository versions for update job, got %+v", update.Status)
	}

	failed := &v1.FirmwareUpdateJob{}
	applyDiscoveredComponentStatus(failed, discoveredComponentUpdate{FailureDetail: "firmware image not found in repository"})
	if failed.Status.JobState != v1.CampaignStateFailed || failed.Status.ErrorDetail != "firmware image not found in repository" {
		t.Fatalf("expected failed missing-image job, got %+v", failed.Status)
	}
}

func TestSummarizeCampaignJobsOmitsStaleStatusDetails(t *testing.T) {
	jobs := map[string]*v1.FirmwareUpdateJob{
		"failed": {
			Status: v1.FirmwareUpdateJobStatus{JobState: v1.CampaignStateFailed, ErrorDetail: "image missing", Message: "stale message", UpdateVersion: "stale update"},
		},
		"updating": {
			Status: v1.FirmwareUpdateJobStatus{JobState: v1.CampaignStateInProgress, ErrorDetail: "stale error", Message: "stale message"},
		},
	}

	_, childJobs := summarizeCampaignJobs(jobs)
	for _, child := range childJobs {
		if child.JobState == v1.CampaignStateFailed && (child.Message != "" || child.UpdateVersion != "") {
			t.Fatalf("expected failed child stale fields to be omitted, got %+v", child)
		}
		if child.JobState == v1.CampaignStateInProgress && (child.ErrorDetail != "" || child.Message != "") {
			t.Fatalf("expected in-progress child details to be omitted, got %+v", child)
		}
	}
}

func TestCampaignChildJobOmitsEmptyStatusDetails(t *testing.T) {
	encoded, err := json.Marshal(v1.CampaignChildJob{})
	if err != nil {
		t.Fatalf("marshal CampaignChildJob: %v", err)
	}
	output := string(encoded)
	for _, unexpected := range []string{`"errorDetail"`, `"message"`, `"updateVersion"`} {
		if strings.Contains(output, unexpected) {
			t.Fatalf("expected serialized child job to omit %s, got %s", unexpected, output)
		}
	}
}

func TestReconcileDesiredCampaignJobs_SequencesPerTargetAcrossReconciles(t *testing.T) {
	ctx := context.Background()
	client, cleanup := setupReconcilerTestStorageClient(t)
	defer cleanup()

	reconciler := NewDefaultFirmwareUpdateCampaignReconciler(client, nil)

	keyA := "10.0.0.10|/redfish/v1/UpdateService/FirmwareInventory/A"
	keyB := "10.0.0.10|/redfish/v1/UpdateService/FirmwareInventory/B"
	desiredJobs := []desiredCampaignJob{
		buildTestDesiredCampaignJob(keyB, "10.0.0.10", "job-b"),
		buildTestDesiredCampaignJob(keyA, "10.0.0.10", "job-a"),
	}

	jobsByKey := make(map[string]*v1.FirmwareUpdateJob)
	createdAny, err := reconciler.reconcileDesiredCampaignJobs(ctx, desiredJobs, jobsByKey)
	if err != nil {
		t.Fatalf("first reconcileDesiredCampaignJobs failed: %v", err)
	}
	if !createdAny {
		t.Fatalf("expected first reconcile pass to create a child job")
	}
	if len(jobsByKey) != 1 {
		t.Fatalf("expected only one child job to be created in first pass, got %d", len(jobsByKey))
	}
	firstJob, exists := jobsByKey[keyA]
	if !exists {
		t.Fatalf("expected deterministic ordering to create key %q first", keyA)
	}
	if firstJob.Metadata.UID == "" {
		t.Fatalf("expected created job to have generated UID")
	}
	if _, exists := jobsByKey[keyB]; exists {
		t.Fatalf("did not expect second child job for the same target to be created in first pass")
	}

	storedFirstPass, err := client.List(ctx, "FirmwareUpdateJob")
	if err != nil {
		t.Fatalf("list FirmwareUpdateJob after first pass failed: %v", err)
	}
	if len(storedFirstPass) != 1 {
		t.Fatalf("expected 1 stored child job after first pass, got %d", len(storedFirstPass))
	}

	firstJob.Status.JobState = v1.CampaignStateCompleted
	if err := client.Update(ctx, firstJob); err != nil {
		t.Fatalf("update first child job status failed: %v", err)
	}

	createdAny, err = reconciler.reconcileDesiredCampaignJobs(ctx, desiredJobs, jobsByKey)
	if err != nil {
		t.Fatalf("second reconcileDesiredCampaignJobs failed: %v", err)
	}
	if !createdAny {
		t.Fatalf("expected second reconcile pass to create next child job")
	}
	if len(jobsByKey) != 2 {
		t.Fatalf("expected both child jobs to exist after second pass, got %d", len(jobsByKey))
	}
	secondJob, exists := jobsByKey[keyB]
	if !exists {
		t.Fatalf("expected second child key %q to be created after first job completed", keyB)
	}
	if secondJob.Metadata.UID == "" {
		t.Fatalf("expected second created job to have generated UID")
	}

	storedSecondPass, err := client.List(ctx, "FirmwareUpdateJob")
	if err != nil {
		t.Fatalf("list FirmwareUpdateJob after second pass failed: %v", err)
	}
	if len(storedSecondPass) != 2 {
		t.Fatalf("expected 2 stored child jobs after second pass, got %d", len(storedSecondPass))
	}
}

func buildTestDesiredCampaignJob(key, targetAddress, name string) desiredCampaignJob {
	job := &v1.FirmwareUpdateJob{
		APIVersion: "hardware.fabrica.dev/v1",
		Kind:       "FirmwareUpdateJob",
		Metadata: fabrica.Metadata{
			Name: name,
			Annotations: map[string]string{
				v1.CampaignTargetAnnotation:   targetAddress,
				v1.CampaignChildKeyAnnotation: key,
			},
		},
		Spec: v1.FirmwareUpdateJobSpec{
			TargetAddress:      targetAddress,
			SecretID:           "test-secret",
			ServerProxyAddress: "127.0.0.1",
		},
	}

	return desiredCampaignJob{key: key, job: job}
}

func TestDesiredCampaignJobsDefaultsToInventoryDiscovery(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		discovery *v1.DiscoverySpec
	}{
		{name: "omitted"},
		{name: "empty", discovery: &v1.DiscoverySpec{}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			campaign := &v1.FirmwareUpdateCampaign{
				Metadata: fabrica.Metadata{Name: "automatic", UID: t.Name()},
				Spec: v1.FirmwareUpdateCampaignSpec{
					Discovery: scenario.discovery,
					Targets:   []v1.FirmwareCampaignTarget{{TargetAddress: "node"}},
				},
			}
			target := campaign.Spec.Targets[0]
			t.Cleanup(func() { forgetCampaignDiscoveryPlans(campaign.Metadata.UID) })
			storeCampaignDiscoveryPlan(campaignDiscoveryCacheKey(campaign, target), []discoveredComponentUpdate{
				{Identifier: "BMC", TargetURI: "/inventory/BMC", OCIReference: "registry:5000/firmware:bmc"},
				{Identifier: "BIOS", TargetURI: "/inventory/BIOS", OCIReference: "registry:5000/firmware:bios"},
			})
			reconciler := &FirmwareUpdateCampaignReconciler{}
			jobs, err := reconciler.desiredCampaignJobs(context.Background(), campaign, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs) != 2 {
				t.Fatalf("expected inventory-discovered component jobs, got %d", len(jobs))
			}
			for i, component := range []string{"BMC", "BIOS"} {
				job := jobs[i].job
				if job.Spec.Component != component || len(job.Spec.Targets) != 1 || job.Spec.Targets[0] != "/inventory/"+component || job.Status.ResolvedReference == "" {
					t.Fatalf("unexpected discovered child: %+v", job)
				}
			}
		})
	}
}

func strPtr(value string) *string {
	return &value
}

func TestCampaignDiscoveredReferenceSurvivesStorage(t *testing.T) {
	ctx := context.Background()
	client, cleanup := setupReconcilerTestStorageClient(t)
	defer cleanup()
	campaign := &v1.FirmwareUpdateCampaign{
		APIVersion: "hardware.fabrica.dev/v1",
		Metadata:   fabrica.Metadata{Name: "discovered", UID: "campaign-1"},
	}
	reference := "registry:5000/firmware:bmc-v2"
	child := campaignToChildJob(campaign, v1.FirmwareCampaignTarget{TargetAddress: "bmc"}, "bmc", &reference, nil, "BMC", []string{"/inventory/BMC"})
	child.Metadata.UID = "child-1"
	if err := child.Validate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := client.Create(ctx, child); err != nil {
		t.Fatal(err)
	}
	stored, err := client.Get(ctx, "FirmwareUpdateJob", child.Metadata.UID)
	if err != nil {
		t.Fatal(err)
	}
	restored, ok := stored.(*v1.FirmwareUpdateJob)
	if !ok || restored.Status.ResolvedReference != reference {
		t.Fatalf("discovered image selection was lost: %+v", stored)
	}
	spec, err := json.Marshal(restored.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(spec), "ociReference") || strings.Contains(string(spec), "repository") {
		t.Fatalf("internal image selection leaked into API inputs: %s", spec)
	}
}

func setupReconcilerTestStorageClient(t *testing.T) (*storage.StorageClient, func()) {
	t.Helper()

	if !resource.IsResourceKindRegistered("FirmwareUpdateJob") {
		resource.RegisterResourcePrefix("FirmwareUpdateJob", "firmwareupdatejob")
	}

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared&_fk=1", t.Name())
	sqlDB, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("open sqlite3 test database: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	entClient := ent.NewClient(ent.Driver(entsql.OpenDB("sqlite3", sqlDB)))
	if err := entClient.Schema.Create(context.Background(), migrate.WithDropIndex(true), migrate.WithDropColumn(true)); err != nil {
		t.Fatalf("create test schema: %v", err)
	}

	storage.SetEntClient(entClient)
	client := storage.NewStorageClient()

	cleanup := func() {
		_ = entClient.Close()
		_ = sqlDB.Close()
	}

	return client, cleanup
}
