// Command faultlab is the fault-injection lab of the Audit-10 realtime verification. It is for
// disposable environments only: a fault-injecting HTTP load balancer, a controllable PostgreSQL TCP
// proxy and an independent delivery oracle that drives tenant traffic and subscribers through them.
//
//	faultlab lb      -listen A -admin B -backends name=host:port,...   HTTP balancer with failover and fault hooks
//	faultlab pgproxy -listen A -admin B -target host:port              TCP proxy that can pause or reset connections
//	faultlab drive   -base URL -db DSN ...                              traffic, subscribers and the oracle
//	faultlab sse     -base URL -collection C [-cursor ID]               prints the frames of one subscription
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: faultlab lb|pgproxy|drive [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "lb":
		err = runLB(os.Args[2:])
	case "pgproxy":
		err = runPGProxy(os.Args[2:])
	case "drive":
		err = runDrive(os.Args[2:])
	case "sse":
		err = runSSE(os.Args[2:])
	default:
		err = fmt.Errorf("unknown subcommand %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "faultlab:", err)
		os.Exit(1)
	}
}
