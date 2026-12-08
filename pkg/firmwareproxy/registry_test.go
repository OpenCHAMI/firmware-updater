package firmwareproxy

import "testing"

func TestConfiguredRepository(t *testing.T) {
	for _, repository := range []string{"registry:5000/firmware", "registry/firmware", "example.com/org/firmware", "127.0.0.1:5000/firmware", "[::1]:5000/firmware"} {
		t.Run(repository, func(t *testing.T) {
			t.Setenv(EnvRegistryHost, repository)
			repo, err := NewRepository()
			if err != nil {
				t.Fatal(err)
			}
			if repo.Reference.Registry+"/"+repo.Reference.Repository != repository {
				t.Fatalf("unexpected reference: %+v", repo.Reference)
			}
		})
	}
	for _, repository := range []string{"", "registry:5000", "registry", "https://registry:5000/firmware", "registry:5000/firmware:v1", "registry:5000/", "registry:5000?x=y", "user@registry:5000/firmware"} {
		t.Run("invalid-"+repository, func(t *testing.T) {
			t.Setenv(EnvRegistryHost, repository)
			if _, err := NewRepository(); err == nil {
				t.Errorf("accepted invalid repository %q", repository)
			}
		})
	}
}

func TestValidateTag(t *testing.T) {
	for _, tag := range []string{"v1", "1.2.3", "latest"} {
		if err := ValidateTag(tag); err != nil {
			t.Errorf("%q: %v", tag, err)
		}
	}
	for _, tag := range []string{"", "firmware:v1", "other/firmware:v1", "v1@sha256:abc"} {
		if err := ValidateTag(tag); err == nil {
			t.Errorf("accepted invalid tag %q", tag)
		}
	}
}
