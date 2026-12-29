package process

import (
	"fmt"
	"os"
	"strings"
)

func foregroundName(pid int) string {
	name, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	return strings.TrimSpace(string(name))
}
