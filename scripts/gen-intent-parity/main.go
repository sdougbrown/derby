// gen-intent-parity writes the pinned Go client's answers for Derby's fixtures.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/sdougbrown/poo/client"
	"github.com/sdougbrown/poo/client/base"
	"github.com/sdougbrown/poo/wire/protocol"
)

type route struct {
	Intent string          `json:"intent"`
	Args   json.RawMessage `json:"args"`
	Method string          `json:"method,omitempty"`
	Params any             `json:"params,omitempty"`
	Error  *protocol.Error `json:"error,omitempty"`
}

type parity struct {
	Fixture        string                           `json:"fixture"`
	AskOutstanding bool                             `json:"ask_outstanding"`
	Conditions     map[string]any                   `json:"conditions"`
	Availability   map[string]protocol.Availability `json:"availability"`
	Routes         []route                          `json:"routes"`
}

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		log.Fatal("usage: gen-intent-parity <poo-contract-dir>")
	}
	if err := generate(os.Args[1]); err != nil {
		log.Fatal(err)
	}
}

func generate(dir string) error {
	table, err := os.ReadFile(filepath.Join(dir, "intents.umpire.json"))
	if err != nil {
		return err
	}
	if !bytes.Equal(table, base.Intents) {
		return fmt.Errorf("vendored intent table differs from the pinned poo module")
	}
	evaluator, err := client.NewIntentEvaluator()
	if err != nil {
		return err
	}
	paths, err := filepath.Glob(filepath.Join(dir, "state", "*.json"))
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("no state fixtures in %s", dir)
	}

	cases := make([]parity, 0, 2*len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var fixture struct {
			State client.State `json:"state"`
		}
		if err := json.Unmarshal(data, &fixture); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		state := fixture.State
		routes := routesFor(state)
		for _, ask := range []bool{false, true} {
			available, err := evaluator.Availability(state, ask)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			cases = append(cases, parity{filepath.Base(path), ask, client.Conditions(state), available, routes})
		}
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	return out.Encode(struct {
		Order []string `json:"order"`
		Cases []parity `json:"cases"`
	}{evaluator.Order(), cases})
}

func routesFor(state client.State) []route {
	router := client.Router{SessionID: state.Session.ID, State: state}
	var routes []route
	add := func(intent, args string) {
		raw := json.RawMessage(args)
		method, params, err := client.RouteIntent(router, intent, raw)
		routes = append(routes, route{intent, raw, method, params, err})
	}
	add("prompt.submit", `{"text":"  a prompt  "}`)
	add("run.steer", `{"text":"a message"}`)
	add("run.cancel", `{}`)
	add("run.background", `{}`)
	for _, handle := range slices.Sorted(maps.Keys(state.Calls)) {
		arg, _ := json.Marshal(handle)
		add("run.background", `{"handle":`+string(arg)+`}`)
	}
	add("job.cancel", `{"job":"missing-job"}`)
	for _, job := range slices.Sorted(maps.Keys(state.Jobs)) {
		arg, _ := json.Marshal(job)
		add("job.cancel", `{"job":`+string(arg)+`}`)
	}
	return routes
}
