package paths

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func containerDetected() bool {
	for _, file := range []string{"/.dockerenv", "/run/.containerenv", "/dev/lxc"} {
		if _, err := os.Stat(file); err == nil {
			return true
		}
	}
	if os.Getenv("container") != "" || os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return true
	}
	switch parentProcessName() {
	case "tini", "dumb-init", "s6-svscan", "runsv", "runsvdir", "catatonit":
		return true
	case executableBaseName():
		return true
	}
	if data, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		for _, marker := range []string{"docker", "kubepods", "lxc"} {
			if strings.Contains(string(data), marker) {
				return true
			}
		}
	}
	return false
}

func executableBaseName() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return baseName(exe)
}

func baseName(path string) string {
	if i := strings.LastIndexAny(path, `/\`); i >= 0 {
		return path[i+1:]
	}
	return path
}

func parentProcessName() string {
	ppid := os.Getppid()
	if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", ppid)); err == nil {
		return strings.TrimSpace(string(data))
	}
	if output, err := exec.Command("ps", "-p", strconv.Itoa(ppid), "-o", "comm=").Output(); err == nil {
		return strings.TrimSpace(string(output))
	}
	return ""
}
