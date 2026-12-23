package main

import (
	"flag"
	"fmt"

	"github.com/vctr/compute-hub/services/agent/internal/config"
)

type ciFlags struct {
	allow, sudo        *bool
	cpus, memory, jobs *int
	image              *string
}

func addCIFlags(fs *flag.FlagSet) ciFlags {
	return ciFlags{
		allow:  fs.Bool("allow-ci", false, "Allow GitHub Actions jobs in limited containers (needs podman or docker)"),
		cpus:   fs.Int("ci-cpus", 0, "CPUs CI may use (0 = half)"),
		memory: fs.Int("ci-memory", 0, "Memory in MB CI may use (0 = half)"),
		jobs:   fs.Int("ci-jobs", 1, "Jobs at the same time"),
		image:  fs.String("ci-image", "", "Runner container image (default: the official GitHub one)"),
		sudo:   fs.Bool("ci-allow-sudo", false, "Let jobs use sudo inside their container"),
	}
}

// apply changes only the settings that were passed.
func (f ciFlags) apply(fs *flag.FlagSet, cfg *config.Config) (changed bool) {
	fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "allow-ci":
			cfg.AllowCI = *f.allow
		case "ci-cpus":
			cfg.CICPUs = max(0, *f.cpus)
		case "ci-memory":
			cfg.CIMemoryMB = max(0, *f.memory)
		case "ci-jobs":
			cfg.CIMaxJobs = min(max(1, *f.jobs), 16)
		case "ci-image":
			cfg.CIImage = *f.image
		case "ci-allow-sudo":
			cfg.CIAllowSudo = *f.sudo
		default:
			return
		}
		changed = true
	})
	return changed
}

func printCI(cfg config.Config) {
	if !cfg.AllowCI {
		fmt.Println("  CI jobs: off")
		return
	}
	share := func(n int, unit string) string {
		if n <= 0 {
			return "half of " + unit
		}
		return fmt.Sprintf("%d %s", n, unit)
	}
	fmt.Printf("  CI jobs: on, %s, %s, %d at a time\n", share(cfg.CICPUs, "CPUs"), share(cfg.CIMemoryMB, "MB"), max(1, cfg.CIMaxJobs))
}
