package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/term"
)

// onTerminal reports whether stdin is a terminal: `kith run serve` typed in
// a shell, or run from kith's TUI, rather than started in the background.
// /dev/null, which `docker exec -d` gives, is a character device too.
func onTerminal() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

// stty runs stty on the terminal of stdin.
func stty(args ...string) {
	cmd := exec.Command("stty", args...)
	cmd.Stdin = os.Stdin
	_ = cmd.Run()
}

const consoleHelp = "keys: s status  r reload banner  o open  h help  q quit"

// console reads keys while the app serves, one at a time, until q, or until
// serving fails.
func (a app) console(failed <-chan error) error {
	// Keys without Enter, not echoed; output still ends lines properly.
	stty("-icanon", "-echo", "min", "1")
	defer stty("icanon", "echo")
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	fmt.Println(consoleHelp)
	keys := make(chan byte)
	go func() {
		buf := make([]byte, 1)
		for {
			if n, err := os.Stdin.Read(buf); err != nil {
				close(keys)
				return
			} else if n == 1 {
				keys <- buf[0]
			}
		}
	}()
	for {
		select {
		case err := <-failed:
			return err
		case sig := <-sigs:
			fmt.Printf("\nshop: %v, stopping\n", sig)
			stty("icanon", "echo")
			os.Exit(128 + int(sig.(syscall.Signal)))
		case k, ok := <-keys:
			if !ok {
				// No more keys: keep serving.
				keys = nil
				continue
			}
			switch k {
			case 'q':
				fmt.Println("shop: bye")
				return nil
			case 's':
				a.printStatus()
			case 'r':
				banner.set(readBanner(a.mount))
				text, err := banner.get()
				if err != "" {
					fmt.Println("banner:", err)
				} else {
					fmt.Printf("banner reloaded from the Mount: %q (the Mount is what kith wrote at start: a new value needs the app run again)\n", text)
				}
			case 'o':
				fmt.Printf("open http://localhost:%s on your computer\n", hostPort(a.machine))
			case 'h', '?':
				fmt.Println(consoleHelp)
			}
		}
	}
}

// hostPort is the port of the computer running the sandbox that reaches
// this node's app.
func hostPort(machine string) string {
	switch machine {
	case "alpha":
		return "8081"
	case "bravo":
		return "8082"
	case "charlie":
		return "8083"
	}
	return "8080"
}

func (a app) printStatus() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	fmt.Printf("%s · project %s · config %s (%s)\n", a.machine, orNone(a.project), orNone(a.config), orNone(a.environment))
	for _, c := range []check{a.checkDB(ctx), a.checkPayments(ctx), a.checkSession()} {
		mark := "✓"
		if !c.OK {
			mark = "✗"
		}
		fmt.Printf("  %s %-9s %s\n", mark, c.Name, c.Detail)
	}
}
