package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// container is the container that a session runs in. The CSCS Container Engine
// starts it, as described by an environment definition file (EDF). One of the
// fields is set.
type container struct {
	name  string // an EDF that is installed on the cluster
	file  []byte // the content of an EDF on the user's machine
	image string // an image, in the form that the Container Engine uses
}

// edfFileName is the name of the user's own EDF in the session's directory.
const edfFileName = "user.toml"

// Values that become part of the job script and of an EDF.
var (
	edfNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+-]*$`)
	imageRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:#+-]*$`)
)

// maxEDF is more than any EDF needs, and less than FirecREST accepts.
const maxEDF = 1 << 20

// edfContainer returns the container for an EDF: a file on this machine if
// value has a "/" or ends in ".toml", otherwise the name of one that is
// installed on the cluster. A relative path is relative to dir.
func edfContainer(value, dir string) (*container, error) {
	if !strings.Contains(value, "/") && !strings.HasSuffix(value, ".toml") {
		if !edfNameRE.MatchString(value) {
			return nil, fmt.Errorf("invalid name of an EDF: %q", value)
		}
		return &container{name: value}, nil
	}
	path := expandHome(value)
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("the EDF has to be on this machine, or be the name of one that is installed on the cluster: %w", err)
	}
	if err := checkEDF(data); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &container{file: data}, nil
}

// checkEDF finds the mistakes in an EDF that would otherwise show only when
// the job starts, which can be hours later. The rest is left to the Container
// Engine.
func checkEDF(data []byte) error {
	if len(data) > maxEDF {
		return errors.New("too large for an EDF")
	}
	var edf struct {
		Image string `toml:"image"`
		Base  any    `toml:"base_environment"` // a string, or a list of them
	}
	if err := toml.Unmarshal(data, &edf); err != nil {
		return err
	}
	list, ok := edf.Base.([]any)
	if !ok && edf.Base != nil {
		list = []any{edf.Base}
	}
	bases := 0
	for _, b := range list {
		base, ok := b.(string)
		if !ok {
			return errors.New("base_environment has to be a string, or a list of strings")
		}
		if base == "" {
			continue
		}
		bases++
		// Only this one file is copied to the cluster.
		if strings.Contains(base, "/") && base[0] != '/' && base[0] != '$' {
			return fmt.Errorf("base_environment %q is a relative path, which does not exist on the cluster: use the name of an EDF that is installed there, or an absolute path", base)
		}
	}
	if edf.Image == "" && bases == 0 {
		return errors.New("the EDF has no image and no base_environment, so there would be no container")
	}
	return nil
}

// imageContainer returns the container for an image in a registry, named as
// for docker or as for the Container Engine.
func imageContainer(value string) (*container, error) {
	image := strings.TrimPrefix(value, "docker://")
	switch {
	case strings.HasPrefix(image, "/") || strings.HasSuffix(image, ".sqsh") || strings.HasSuffix(image, ".squashfs"):
		return nil, fmt.Errorf("the image %q is a file: describe it in an EDF, and use --edf", value)
	case strings.Contains(image, "@"):
		return nil, fmt.Errorf("the image %q has a digest or a user name, which is not supported: use a tag, or an EDF", value)
	case !imageRE.MatchString(image):
		return nil, fmt.Errorf("invalid name of an image: %q", value)
	}
	// The Container Engine separates the registry with a "#". As for docker,
	// the first part is a registry if it looks like a host name.
	if first, rest, ok := strings.Cut(image, "/"); ok && !strings.Contains(image, "#") &&
		(strings.ContainsAny(first, ".:") || first == "localhost") {
		image = first + "#" + rest
	}
	return &container{image: image}, nil
}

// startScript is shell text that starts the agent in the container, in place
// of the shell. It uses $bin and $dir.
//
// The Container Engine gets an EDF that adds the agent to the user's, or that
// describes the image. The job writes it, because only there the paths are
// known.
func (c *container) startScript() string {
	var b strings.Builder
	b.WriteString(`mounts="\"$bin:$bin:ro\""` + "\n")
	if c.image != "" {
		fmt.Fprintf(&b, `[ -n "$SCRATCH" ] || [ ! -r /etc/profile.d/cscs.sh ] || . /etc/profile.d/cscs.sh
for d in "$SCRATCH" "$STORE"; do
    if [ -d "$d" ]; then mounts="$mounts, \"$d:$d\""; fi
done
{
    echo 'image = "%s"'
    if [ -d "$SCRATCH" ]; then echo "workdir = \"$SCRATCH\""; fi
`, c.image)
	} else {
		base := c.name
		if c.file != nil {
			base = "$dir/" + edfFileName
		}
		fmt.Fprintf(&b, "{\n"+`    echo "base_environment = \"%s\""`+"\n", base)
	}
	// The agent gets the session file, which has the auth key, on standard
	// input. So the file is not on disk while the image is downloaded, and is
	// not mounted in the container. The shell reads it first: a file on NFS
	// that is deleted while it is open stays there under another name.
	//
	// srun gets all CPUs of the job, and lets other steps use them too.
	b.WriteString(`    echo "mounts = [$mounts]"
} > "$dir/alps.toml" || exit 1
session=$(cat "$dir/agent.json") || exit 1
rm -f "$dir/agent.json"
exec srun --nodes=1 --ntasks=1 --overlap --cpu-bind=none --environment="$dir/alps.toml" \
    "$bin" agent --container --session - <<END_OF_SESSION
$session
END_OF_SESSION
`)
	return b.String()
}
