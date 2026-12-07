package distproxy

import (
	"cmp"
	"context"
	"os"
	"strings"
)

// runPodmanOnce runs bin with args and the files of the run, and returns its
// exit code.
func runPodmanOnce(
	ctx context.Context,
	bin string,
	files podmanFiles,
	args []string,
	run PodmanRun,
	plan podmanPlan,
) (int, error) {
	return runChild(ctx, childProcess{
		name:      "podman",
		bin:       bin,
		args:      args,
		env:       podmanEnv(os.Environ(), files),
		stdin:     run.Stdin,
		stdout:    run.Stdout,
		stderr:    run.Stderr,
		termGrace: cmp.Or(plan.termGrace, podmanTermGrace),
		killGrace: cmp.Or(plan.killGrace, podmanKillGrace),
	})
}

// podmanEnv returns environ with CONTAINERS_REGISTRIES_CONF set to the
// registries.conf of files. It drops CONTAINERS_REGISTRIES_CONF_OVERRIDE,
// because podman merges that file on top of the registries.conf and it could
// undo the redirects and the blocks.
//
// With a policy in files, it sets CONTAINERS_POLICY_JSON to it in place of
// any inherited value. Without one, an inherited value passes through.
func podmanEnv(environ []string, files podmanFiles) []string {
	env := make([]string, 0, len(environ)+2)

	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if name == "CONTAINERS_REGISTRIES_CONF" || name == "CONTAINERS_REGISTRIES_CONF_OVERRIDE" ||
			(files.policy != "" && name == "CONTAINERS_POLICY_JSON") {
			continue
		}

		env = append(env, kv)
	}

	env = append(env, "CONTAINERS_REGISTRIES_CONF="+files.registriesConf)
	if files.policy != "" {
		env = append(env, "CONTAINERS_POLICY_JSON="+files.policy)
	}

	return env
}
