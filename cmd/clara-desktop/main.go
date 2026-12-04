//go:build darwin && desktop && cgo

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"clara/internal/desktop"
	"clara/web"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const appName = "Clara Desktop"
const bundleID = "app.clara.desktop"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "clara-desktop:", err)
		os.Exit(1)
	}
}

func run() error {
	home := os.Getenv("CLARA_DESKTOP_HOME")
	if home == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		home = filepath.Join(config, desktopProfileName)
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return err
	}
	code, err := codeExecutable()
	if err != nil {
		return err
	}
	appIcon, menuIcon := web.DesktopIcons()

	var mainWindow atomic.Pointer[application.WebviewWindow]
	showWindow := func() {
		if window := mainWindow.Load(); window != nil {
			if window.IsMinimised() {
				window.UnMinimise()
			}
			window.Show().Focus()
		}
	}
	namespace := sha256.Sum256([]byte(home))
	instanceID := fmt.Sprintf("%s.%x", bundleID, namespace[:12])
	app := application.New(application.Options{
		Name: appName,
		Icon: appIcon,
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:               instanceID,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { showWindow() },
		},
	})
	menu := app.Menu.New()
	menu.Add("打开 Clara Desktop").OnClick(func(*application.Context) { showWindow() })
	menu.AddSeparator()
	menu.Add("退出 Clara Desktop").OnClick(func(*application.Context) { app.Quit() })
	var tray *application.SystemTray
	var trayMu sync.Mutex
	updateTray := func(preferences desktop.Preferences) {
		trayMu.Lock()
		defer trayMu.Unlock()
		if preferences.MenuBar {
			if tray == nil {
				tray = app.SystemTray.New().SetIcon(menuIcon).SetMenu(menu)
				tray.SetTooltip(appName)
			} else {
				tray.Show()
			}
		} else if tray != nil {
			tray.Hide()
		}
	}
	chooseFolder := func() (string, error) {
		return app.Dialog.OpenFile().
			CanChooseFiles(false).CanChooseDirectories(true).
			AttachToWindow(mainWindow.Load()).PromptForSingleSelection()
	}
	backend, launchURL, err := desktop.Start(desktop.Options{
		Home: home, Cloud: os.Getenv("CLARA_DESKTOP_CLOUD"), Code: code,
		FrontendDevURL: frontendDevURL(),
		Credentials:    desktopCredentials(home, instanceID),
		OpenBrowser:    app.Browser.OpenURL, ChooseFolder: chooseFolder, PreferencesChanged: updateTray,
	})
	if err != nil {
		return err
	}
	closeBackend := sync.OnceFunc(backend.Close)
	defer closeBackend()
	app.OnShutdown(closeBackend)
	updateTray(backend.Preferences())
	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "main", Title: appName, URL: launchURL,
		Width: 1280, Height: 840, MinWidth: 480, MinHeight: 520,
	})
	mainWindow.Store(window)
	closeWindow := func(event *application.WindowEvent) {
		event.Cancel()
		if backend.Preferences().Background {
			window.Hide()
		} else {
			app.Quit()
		}
	}
	window.RegisterHook(events.Mac.WindowShouldClose, closeWindow)
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { showWindow() })
	return app.Run()
}

func codeExecutable() (string, error) {
	code := os.Getenv("CLARA_DESKTOP_CODE")
	if code == "" {
		executable, err := os.Executable()
		if err != nil {
			return "", err
		}
		directory := filepath.Dir(executable)
		if filepath.Base(directory) == "MacOS" && filepath.Base(filepath.Dir(directory)) == "Contents" {
			directory = filepath.Join(filepath.Dir(directory), "Resources")
		}
		code = filepath.Join(directory, "clara-code")
	}
	code, err := filepath.Abs(code)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(code)
	if err != nil {
		return "", fmt.Errorf("find Clara Code: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("Clara Code is not executable at %s", code)
	}
	return code, nil
}
