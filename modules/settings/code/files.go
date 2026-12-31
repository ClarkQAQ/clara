package setting

import (
	"os"
	"path/filepath"
)

func Home() (string, error) {
	if path := os.Getenv("CLARA_CODE_HOME"); path != "" {
		return filepath.Abs(path)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".clara"), nil
}

// ConfigDirs returns the distinct config roots in increasing precedence order.
// Starting in the user's home can make both roots point at the same directory.
func ConfigDirs(home, cwd string) []string {
	project := filepath.Join(cwd, ".clara")
	if home == project {
		return []string{home}
	}
	if global, err := os.Stat(home); err == nil {
		if local, err := os.Stat(project); err == nil && os.SameFile(global, local) {
			return []string{home}
		}
	}
	return []string{home, project}
}
