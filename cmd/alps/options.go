package main

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

const (
	defaultPartition = "normal"
	defaultTimeLimit = "30m"
)

// connectOptions are the options of one session after the command line, the
// configuration file and the defaults are combined.
type connectOptions struct {
	jobSpec
	cluster string
	via     string
}

// resolveOptions combines the sources of the session's options. A flag given
// on the command line wins over the named configuration, which wins over the
// default.
func resolveOptions(fs *flags, cfg userConfig) (connectOptions, error) {
	var o connectOptions
	var preset configSession
	if name, _ := fs.GetString("config"); name != "" {
		var err error
		if preset, err = cfg.session(name); err != nil {
			return o, err
		}
	}
	pick := func(flag, fromConfig, def string) string {
		if fs.Changed(flag) {
			v, _ := fs.GetString(flag)
			return v
		}
		if fromConfig != "" {
			return fromConfig
		}
		return def
	}
	o.cluster = pick("cluster", preset.Cluster, "")
	o.via = pick("via", cmp.Or(preset.Via, cfg.defaultVia()), "")
	o.partition = pick("partition", preset.Partition, defaultPartition)
	o.account = pick("account", preset.Account, "")
	if err := o.resolveEnvironment(fs, preset); err != nil {
		return o, err
	}
	// A session started from a configuration takes its name, so that
	// 'alps connect --config daint-debug' is followed by 'alps ssh daint-debug'.
	o.session = pick("session", preset.Name, "")

	if o.cluster == "" {
		return o, errors.New("no cluster: give --cluster, or --config with a configuration that names one")
	}
	if err := checkCluster(o.cluster); err != nil {
		return o, err
	}
	if err := checkVia(o.via); err != nil {
		return o, err
	}
	var err error
	if o.limit, err = parseTimeLimit(pick("time", preset.Time, defaultTimeLimit)); err != nil {
		return o, err
	}
	if o.session == "" {
		suffix := make([]byte, 2)
		rand.Read(suffix)
		o.session = o.cluster + "-" + hex.EncodeToString(suffix)
	}
	if err := checkSessionName(o.session); err != nil {
		return o, err
	}
	if o.session == o.cluster {
		// With 'alps setup-ssh', 'ssh <session>' reaches the session: a
		// session with the cluster's name would hide the cluster itself.
		return o, fmt.Errorf("the session cannot have the same name as the cluster (%s)", o.cluster)
	}
	return o, nil
}

// resolveEnvironment sets the uenv or the container of the session. They
// exclude each other, so one of them on the command line replaces whichever the
// named configuration has.
func (o *connectOptions) resolveEnvironment(fs *flags, preset configSession) error {
	o.uenv, o.view = preset.Uenv.Name, preset.Uenv.View
	edf, image := preset.Container.EDF, preset.Container.Image
	edfDir := filepath.Dir(files().config())
	given := 0
	for _, flag := range []string{"uenv", "edf", "image"} {
		if fs.Changed(flag) {
			given++
		}
	}
	if given > 0 {
		o.uenv, _ = fs.GetString("uenv")
		edf, _ = fs.GetString("edf")
		image, _ = fs.GetString("image")
		o.view, edfDir = "", ""
	}
	if fs.Changed("view") {
		o.view, _ = fs.GetString("view")
	}

	set := 0
	for _, v := range []string{o.uenv, edf, image} {
		if v != "" {
			set++
		}
	}
	switch {
	case given > 1:
		return errors.New("--uenv, --edf and --image exclude each other")
	case set > 1:
		return fmt.Errorf("the configuration %s has more than one of a uenv, an EDF and an image", preset.Name)
	case o.view != "" && o.uenv == "":
		return errors.New("--view needs --uenv")
	}
	for _, v := range []string{o.uenv, o.view} {
		if v != "" && !uenvRE.MatchString(v) {
			return fmt.Errorf("invalid name of a uenv or view: %q", v)
		}
	}
	var err error
	if edf != "" {
		o.container, err = edfContainer(edf, edfDir)
	} else if image != "" {
		o.container, err = imageContainer(image)
	}
	return err
}

// connectFlags defines the flags of 'alps connect'.
func connectFlags() *flags {
	fs := newFlags("connect", "usage: alps connect [flags]\n\nstarts a session: submits a job, waits until it runs, and exits.\nuse the session with 'alps ssh <session>'.\n")
	fs.StringP("cluster", "c", "", "cluster to start the session on: "+strings.Join(slices.Sorted(maps.Keys(clusters)), ", "))
	fs.String("via", "", "how to reach the cluster: "+viaF7T+" (FirecREST, with API keys) or "+viaSSH+" ('ssh <cluster>' must work) (default "+defaultVia+")")
	fs.StringP("time", "t", "", "time limit, such as 10m or 3h (default "+defaultTimeLimit+")")
	fs.StringP("partition", "p", "", "Slurm partition (default "+defaultPartition+")")
	fs.StringP("session", "s", "", "name of the session (default: the configuration's name, or a generated name)")
	fs.String("config", "", "take the options from this entry of "+files().config())
	fs.String("uenv", "", "uenv to start in the session")
	fs.String("view", "", "uenv view; needs --uenv")
	fs.String("edf", "", "run the session in the container that this EDF describes: a file on this machine (with a '/', or ending in .toml), or the name of an EDF on the cluster")
	fs.String("image", "", "run the session in a container with this image, such as ubuntu:24.04, with $SCRATCH and $STORE mounted")
	fs.StringP("account", "A", "", "Slurm account to charge (default: your primary project)")
	fs.StringP("auth-key-file", "k", "", "file with the tailnet auth key for the job (default: 'auth-key-file' in the configuration, or "+files().authKey()+")")
	fs.String("client-auth-key-file", "", "join this machine to the tailnet with this auth key instead of a browser login")
	fs.String("agent-binary", "", "agent build to copy to the cluster (default: found beside this program)")
	fs.DurationP("wait", "w", 0, "give up, and cancel the job, if the session has not started after this long (default: wait until it starts)")
	return fs
}
