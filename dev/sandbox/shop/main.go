// Command shop is the kith sandbox's demo app, and the fake third-party
// API it calls:
//
//	shop serve          the notes app on :8080; run it with `kith run serve`
//	shop migrate        create or update the database tables
//	shop seed           add sample notes
//	shop backup <file>  back up the notes with the service account at <file>
//	shop deploy         pretend to release the app
//	shop payments       the fake payments API on :8090
//	shop rotate <name>  give the payments account <name> a new API key, and print it
//
// The app takes its secrets the way kith hands them over: DATABASE_URL,
// SESSION_SECRET and PAYMENTS_API_KEY in the environment, PUBLIC_BANNER in
// the JSON file at $KITH_MOUNT. It reads them once, at start: a changed
// secret reaches it when it is run again.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(":8080")
	case "migrate":
		err = migrate()
	case "seed":
		err = seed()
	case "backup":
		if len(os.Args) != 3 {
			usage()
		}
		err = backup(os.Args[2])
	case "deploy":
		err = deploy()
	case "payments":
		err = servePayments(":8090", keysPath())
	case "rotate":
		if len(os.Args) != 3 {
			usage()
		}
		err = rotate(keysPath(), os.Args[2])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "shop:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: shop serve | migrate | seed | backup <file> | deploy | payments | rotate <account>")
	os.Exit(2)
}
