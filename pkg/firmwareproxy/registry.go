package firmwareproxy

import (
	"fmt"
	"os"
	"strings"

	"oras.land/oras-go/v2/registry"
)

const EnvRegistryHost = "FIRMWARE_UPDATER_REGISTRY_HOST"

// ConfiguredRepository returns the complete OCI repository configured by the operator.
func ConfiguredRepository() (string, error) {
	repository := strings.TrimSpace(os.Getenv(EnvRegistryHost))
	parsed, err := registry.ParseReference(repository)
	if err != nil || parsed.Reference != "" {
		return "", &HTTPStatusError{StatusCode: 503, Message: fmt.Sprintf("%s must contain a registry host and repository path, without a scheme, tag, or digest (for example registry:5000/firmware)", EnvRegistryHost)}
	}
	return repository, nil
}

func ValidateTag(tag string) error {
	parsed, err := registry.ParseReference("registry.invalid/firmware:" + tag)
	if tag == "" || err != nil || parsed.Reference != tag || strings.ContainsAny(tag, ":/@") {
		return &HTTPStatusError{StatusCode: 400, Message: "a valid OCI tag is required"}
	}
	return nil
}
