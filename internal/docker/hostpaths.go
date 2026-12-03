package docker

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/docker/docker/api/types/mount"
)

const hostProbeRoot = "/berth-host-probe"

type HostPath struct {
	Type       string
	Resolved   string
	Identities []string
}

func (p HostPath) Overlaps(other HostPath) bool {
	if len(p.Identities) == 0 || len(other.Identities) == 0 {
		return false
	}
	return slices.Contains(other.Identities, p.Identities[0]) || slices.Contains(p.Identities, other.Identities[0])
}

func (c *Client) HelperImage(ctx context.Context, configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	hostname, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("could not read the agent's hostname to discover its container image: %w; set BACKUP_HELPER_IMAGE explicitly", err)
	}
	info, err := c.ContainerInspect(ctx, hostname)
	if err != nil {
		return "", fmt.Errorf("could not inspect the agent's own container %q to discover its image: %w; set BACKUP_HELPER_IMAGE explicitly", hostname, err)
	}
	return info.Image, nil
}

func (c *Client) ProbeHostPaths(ctx context.Context, image string, labels map[string]string, paths []string) (map[string]HostPath, error) {
	if len(paths) == 0 {
		return map[string]HostPath{}, nil
	}
	for _, path := range paths {
		if strings.ContainsAny(path, "\n\r") {
			return nil, fmt.Errorf("refusing to check a host path containing a line break: %q", path)
		}
	}

	script := `for p in "$@"; do
  fp="` + hostProbeRoot + `$p"
  if [ ! -e "$fp" ]; then t=missing
  elif [ -f "$fp" ]; then t=file
  elif [ -d "$fp" ]; then t=dir
  else t=other; fi
  rp=$(chroot "` + hostProbeRoot + `" readlink -f "$p" 2>/dev/null || true)
  ids=""
  d="$rp"
  while [ -n "$d" ]; do
    id=$(chroot "` + hostProbeRoot + `" stat -c '%d:%i' "$d" 2>/dev/null) || break
    ids="$ids $id"
    [ "$d" = / ] && break
    d=$(dirname "$d")
  done
  printf 'BERTH_NODE\n%s\n%s\n%s\n%s\n' "$p" "$t" "$rp" "$ids"
done`

	spec := ContainerRunSpec{
		Image:      image,
		Entrypoint: append([]string{"/bin/sh", "-c", script, "sh"}, paths...),
		Env:        []string{},
		Mounts: []mount.Mount{
			{Type: mount.TypeBind, Source: "/", Target: hostProbeRoot, ReadOnly: true},
		},
		Labels: labels,
	}

	var buffer bytes.Buffer
	exitCode, err := c.RunContainer(ctx, spec, &buffer, &buffer)
	if err != nil {
		return nil, fmt.Errorf("failed to check paths on the host: %w", err)
	}
	if exitCode != 0 {
		return nil, fmt.Errorf("host path check failed with exit code %d: %s", exitCode, strings.TrimSpace(buffer.String()))
	}
	return parseHostPaths(buffer.String()), nil
}

func parseHostPaths(output string) map[string]HostPath {
	probes := map[string]HostPath{}
	lines := strings.Split(output, "\n")
	for i := 0; i < len(lines); i++ {
		if lines[i] != "BERTH_NODE" || i+4 >= len(lines) {
			continue
		}
		probes[lines[i+1]] = HostPath{Type: lines[i+2], Resolved: lines[i+3], Identities: strings.Fields(lines[i+4])}
		i += 4
	}
	return probes
}
