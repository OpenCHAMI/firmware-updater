package firmwareimages

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/user/firmware-updater/pkg/firmwareproxy"
)

func TestPushRequiresConfiguredRepository(t *testing.T) {
	t.Setenv(firmwareproxy.EnvRegistryHost, "")
	for _, tag := range []string{"v1", "firmware:v1", "other/firmware:v1"} {
		_, err := PushFirmwareImage(context.Background(), PushRequest{
			Tag: tag, Version: "1.0.0", Targets: []string{"BMC"},
		}, strings.NewReader("firmware"), "firmware.bin")
		var statusError *firmwareproxy.HTTPStatusError
		wantStatus := 400
		if tag == "v1" {
			wantStatus = 503
		}
		if !errors.As(err, &statusError) || statusError.StatusCode != wantStatus {
			t.Errorf("%s: expected %d, got %v", tag, wantStatus, err)
		}
	}
}
