package v1

import (
	"context"
	"encoding/json"
	"testing"
)

func TestRegistryInputValidation(t *testing.T) {
	for _, spec := range []string{
		`{"component":"BMC","discovery":{"hardwareModel":"model","version":"latest"}}`,
		`{"ociReference":"firmware:v1"}`,
		`{"ociReference":null,"discovery":{}}`,
		`{"repository":"firmware","discovery":{}}`,
		`{"discovery":{"repository":"firmware"}}`,
		`{"discovery":{"repository":null}}`,
		`{"OCIReference":"other/firmware:v1"}`,
		`{"discovery":{"Repository":"firmware"}}`,
	} {
		var job FirmwareUpdateJobSpec
		var campaign FirmwareUpdateCampaignSpec
		wantError := spec != `{"component":"BMC","discovery":{"hardwareModel":"model","version":"latest"}}`
		for name, err := range map[string]error{"job": json.Unmarshal([]byte(spec), &job), "campaign": json.Unmarshal([]byte(spec), &campaign)} {
			if (err != nil) != wantError {
				t.Errorf("%s %s: %v", name, spec, err)
			}
		}
	}
	job := FirmwareUpdateJob{Spec: FirmwareUpdateJobSpec{
		Component: "BMC", Discovery: &DiscoverySpec{HardwareModel: "model", Version: "latest"},
	}}
	if err := job.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
}
