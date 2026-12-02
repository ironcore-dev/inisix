//go:build linux

// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

// Command inisix is an INI (IronCore Network Interface) plugin, see INI.md.
// A machine runtime invokes it with the INI_COMMAND environment variable
// set, passing the attachment as a JSON object on stdin and receiving the
// result as a JSON object on stdout. For operators it provides the init
// subcommand to provision the prefix store.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"strconv"

	"github.com/ironcore-dev/inisix/ini"
	"github.com/ironcore-dev/inisix/internal/store"
	"github.com/ironcore-dev/inisix/internal/tap"
)

// nameRE is the attachment name grammar of INI.md §3.
var nameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,13}[a-z0-9])?$`)

func main() {
	err := Main()
	if err != nil {
		fmt.Fprintf(os.Stderr, "inisix: %s\n", err.Error())
		os.Exit(1)
	}
}

func Main() (err error) {
	if len(os.Args) > 1 {
		// CLI mode
		switch os.Args[1] {
		case "init":
			err = initCmd(os.Args[2:])
		default:
			err = fmt.Errorf("uknown cli command %q", os.Args[1])
		}
		if err != nil {
			return err
		}

		return nil
	} else if os.Getenv("INI_COMMAND") != "" {
		// INI mode
		err = protocol(os.Getenv("INI_COMMAND"))
		if err != nil {
			if encodeErr := json.NewEncoder(os.Stdout).Encode(map[string]string{
				"error": err.Error(),
			}); encodeErr != nil {
				return errors.Join(err, fmt.Errorf("write error response: %w", encodeErr))
			}
			return err
		}

		return nil
	} else {
		usage()
		return fmt.Errorf("neither CLI command nor INI command provided")
	}
}

// protocol executes one INI invocation: the command from INI_COMMAND, one
// JSON object {"name": "...", "hostname": "..."} on stdin, the result on
// stdout.
func protocol(cmd string) error {
	var (
		add func(string, ini.CmdAdd) (ini.ResultAdd, error)
		del func(string, ini.CmdDel) error
	)
	switch os.Getenv("INISIX_MODE") {
	case "tap":
		add, del = tap.Add, tap.Del
	default:
		return fmt.Errorf("unknown INISIX_MODE %q", os.Getenv("INISIX_MODE"))
	}

	var in struct {
		Name     string `json:"name"`
		Hostname string `json:"hostname"`
	}
	err := json.NewDecoder(os.Stdin).Decode(&in)
	if err != nil {
		return fmt.Errorf("invalid input on stdin: %w", err)
	}
	if !nameRE.MatchString(in.Name) {
		return fmt.Errorf("invalid attachment name %q (INI.md §3)", in.Name)
	}

	storePath := store.PrefixPath()
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	switch cmd {
	case "ADD":
		if err := ini.ValidateHostname(in.Hostname); err != nil {
			return err
		}
		res, err := add(storePath, ini.CmdAdd{Name: in.Name, Hostname: in.Hostname})
		if err != nil {
			return err
		}

		err = enc.Encode(res)
		if err != nil {
			return err
		}
	case "DEL":
		return del(storePath, ini.CmdDel{Name: in.Name})
	default:
		return fmt.Errorf("unknown INI_COMMAND %q", cmd)
	}

	return nil
}

func initCmd(args []string) error {
	if len(args) == 0 {
		usage()
		return fmt.Errorf("init requirs a sub-command")
	}

	switch args[0] {
	case "prefix":
		return initPrefix(args[1:])
	case "vf":
		return initVF(args[1:])
	default:
		usage()
		return fmt.Errorf("unknown init sub-command %q", args[0])
	}
}

func initPrefix(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("init prefix: want <base-prefix> <prefix-size>")
	}
	prefix, err := netip.ParsePrefix(args[0])
	if err != nil {
		return fmt.Errorf("init prefix: invalid prefix: %w", err)
	}
	size, err := strconv.Atoi(args[1])
	if err != nil {
		return fmt.Errorf("init prefix: invalid prefix size: %w", err)
	}

	_, err = store.CreatePrefix(store.PrefixPath(), prefix.Masked(), size)
	if err != nil {
		return err
	}

	fmt.Printf("inisix: provisioned prefix store at %s\n", store.PrefixPath())
	return nil
}

var bdfAddressRegexp = regexp.MustCompile(`^[0-9a-f]{4}:[0-9a-f]{2}:[0-9a-f]{2}\.[0-9a-f]$`)

func initVF(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("init vf: want at least one <pf>")
	}
	for _, bdf := range args {
		if !bdfAddressRegexp.MatchString(bdf) {
			return fmt.Errorf("init vf: invalid BDF address %q", bdf)
		}
	}

	_, err := store.CreateVirtualFunction(store.VirtualFunctionPath(), args)
	if err != nil {
		return err
	}

	fmt.Printf("inisix: provisioned VF store at %s\n", store.VirtualFunctionPath())
	return nil
}

func usage() {
	fmt.Fprintf(os.Stderr, `inisix - INI (IronCore Network Interface) plugin, see INI.md

Runtime invocation:
  INI_COMMAND=ADD inisix <<<'{"name":"<attachment-name>","hostname":"<machine-name>"}'
  INI_COMMAND=DEL inisix <<<'{"name":"<attachment-name>"}'

Operator commands:
  inisix init prefix <base-prefix> <prefix-size>
    provision the prefix store (default: %s,
    override with INISIX_PREFIX_STORE)

  inisix init vf <pf>...
    provision the VF store (default: %s,
    override with INISIX_VF_STORE)
`, store.PrefixPath(), store.VirtualFunctionPath())
}
