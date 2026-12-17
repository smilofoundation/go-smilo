// devkeys makes the proving and verifying keys of the five circuits for a TEST chain (the live tests of stage B), from one party. The
// secret of the setup is drawn in this process: whoever runs it can forge a proof. A chain which holds value takes the keys of the
// ceremony (docs/runbooks/zbft-stageb-ceremony.md).
//
//	devkeys DIR       DIR must exist; it gets <circuit>.pk, <circuit>.nodevk and genesis-keys.json, and no file is written over
package main

import (
	"fmt"
	"os"

	"go-smilo-stageb-circuit/ceremony"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: devkeys DIR")
		os.Exit(2)
	}
	fmt.Fprintln(os.Stderr, "devkeys: TEST keys from one party: anyone who runs this can forge a proof under them; never for a chain which holds value")
	if err := ceremony.WriteDevKeys(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "devkeys:", err)
		os.Exit(1)
	}
}
