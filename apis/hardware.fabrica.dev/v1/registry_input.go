package v1

import (
	"encoding/json"
	"fmt"
	"strings"
)

func rejectRegistryInputs(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for field := range fields {
		if strings.EqualFold(field, "repository") || strings.EqualFold(field, "ociReference") {
			return fmt.Errorf("%s is no longer accepted; firmware is discovered in FIRMWARE_UPDATER_REGISTRY_HOST", field)
		}
	}
	return nil
}

func (s *DiscoverySpec) UnmarshalJSON(data []byte) error {
	if err := rejectRegistryInputs(data); err != nil {
		return err
	}
	type plain DiscoverySpec
	return json.Unmarshal(data, (*plain)(s))
}

func (s *FirmwareUpdateJobSpec) UnmarshalJSON(data []byte) error {
	if err := rejectRegistryInputs(data); err != nil {
		return err
	}
	type plain FirmwareUpdateJobSpec
	return json.Unmarshal(data, (*plain)(s))
}

func (s *FirmwareUpdateCampaignSpec) UnmarshalJSON(data []byte) error {
	if err := rejectRegistryInputs(data); err != nil {
		return err
	}
	type plain FirmwareUpdateCampaignSpec
	return json.Unmarshal(data, (*plain)(s))
}
