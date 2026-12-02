package images

import "github.com/tech-arch1tect/berth-agent/internal/registryauth"

type CheckImageUpdatesRequest struct {
	RegistryCredentials []registryauth.Credential `json:"registry_credentials,omitempty"`
	DisabledRegistries  []string                  `json:"disabled_registries,omitempty"`
}

type ContainerImageCheckResult struct {
	StackName         string `json:"stack_name"`
	ContainerName     string `json:"container_name"`
	ImageName         string `json:"image_name"`
	CurrentRepoDigest string `json:"current_repo_digest"`
	LatestRepoDigest  string `json:"latest_repo_digest"`
	Error             string `json:"error,omitempty"`
}

type CheckImageUpdatesResponse struct {
	Results []ContainerImageCheckResult `json:"results"`
}

type RunningContainerImage struct {
	StackName     string   `json:"stack_name"`
	ContainerName string   `json:"container_name"`
	ImageName     string   `json:"image_name"`
	RepoDigests   []string `json:"repo_digests"`
}

type ErrorResponse struct {
	Error string `json:"error"`
}
