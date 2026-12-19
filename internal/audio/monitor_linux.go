package audio

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// pw-dump -m emits a snapshot followed by JSON arrays of additions, changes
// and removals (info: null). Keep only routing metadata, never media.
type object struct {
	ID   int    `json:"id"`
	Type string `json:"type"`
	Info *struct {
		Props  map[string]any `json:"props"`
		State  string         `json:"state"`
		Input  int            `json:"input-node-id"`
		Output int            `json:"output-node-id"`
	} `json:"info"`
}

type topology map[int]object

func (t topology) update(batch []object) {
	for _, o := range batch {
		if o.Info == nil {
			delete(t, o.ID)
			continue
		}
		switch o.Type {
		case "PipeWire:Interface:Client", "PipeWire:Interface:Node", "PipeWire:Interface:Link":
			t[o.ID] = o
		}
	}
}

func (t topology) ready() bool {
	var mic, speaker, policy bool
	for _, o := range t {
		p := o.Info.Props
		switch o.Type {
		case "PipeWire:Interface:Client":
			if p["application.process.binary"] == "wireplumber" {
				policy = true
			}
		case "PipeWire:Interface:Node":
			switch p["node.name"] {
			case "kamacu.mic":
				mic = true
			case "kamacu.speaker":
				speaker = true
			}
		}
	}
	return mic && speaker && policy
}

func number(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}

func (t topology) routes(sessions registry) state {
	var result state
	var agents map[string]int
	for _, link := range t {
		if link.Type != "PipeWire:Interface:Link" || link.Info.State != "active" {
			continue
		}
		in, out := t[link.Info.Input], t[link.Info.Output]
		if in.Info == nil || out.Info == nil {
			continue
		}
		var stream object
		var ids *[]string
		switch {
		case out.Info.Props["node.name"] == "kamacu.mic":
			stream, ids = in, &result.Listening
		case in.Info.Props["node.name"] == "kamacu.speaker":
			stream, ids = out, &result.Playing
		default:
			continue
		}
		if agents == nil {
			agents = sessions.AgentProcesses()
		}
		// Trust socket credentials recorded by the private server, never the
		// application.process.id supplied by an audio client.
		client := t[number(stream.Info.Props["client.id"])]
		id := ""
		if client.Info != nil && client.Type == "PipeWire:Interface:Client" {
			id = owner(number(client.Info.Props["pipewire.sec.pid"]), agents, sessions.WorkerDirectory())
		}
		if id == "" {
			// A mixer cannot safely separate an unverified stream. Mute
			// both directions until every connected stream is identified.
			return state{Warning: "An unrecognized audio stream is connected. Sharing is paused."}
		}
		if !slices.Contains(*ids, id) {
			*ids = append(*ids, id)
		}
	}
	slices.Sort(result.Listening)
	slices.Sort(result.Playing)
	return result
}

func parentProcess(pid int) (parent int, leader bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	end := strings.LastIndexByte(string(raw), ')')
	fields := strings.Fields(string(raw[end+1:]))
	if end < 0 || len(fields) < 4 || fields[0] == "Z" {
		return 0, false
	}
	parent, _ = strconv.Atoi(fields[1])
	sid, _ := strconv.Atoi(fields[3])
	return parent, pid == sid
}

// The voice-call helper gets a fresh PID per call. Follow its current
// ancestry up to a live agent. Do not read command lines or environments.
func owner(pid int, agents map[string]int, dir string) string {
	for depth := 0; pid > 1 && depth < 16; depth++ {
		parent, leader := parentProcess(pid)
		if leader {
			old := false
			for id, root := range agents {
				if root == pid {
					return id
				}
				if root == 0 {
					old = true
				}
			}
			if old {
				if id := workerOwner(parent, legacySockets(agents, dir)); id != "" {
					return id
				}
			}
		}
		pid = parent
	}
	return ""
}

// Older workers don't report the PTY leader in their handshake. Match the
// leader's parent to the listening socket in the locked worker directory.
func legacySockets(agents map[string]int, dir string) map[string]string {
	paths := map[string]string{}
	for id, pid := range agents {
		if pid == 0 {
			paths[filepath.Join(dir, id+".sock")] = id
		}
	}
	raw, err := os.ReadFile("/proc/net/unix")
	if err != nil {
		return nil
	}
	sockets := map[string]string{}
	for _, row := range strings.Split(string(raw), "\n") {
		f := strings.Fields(row)
		if len(f) < 8 || f[3] != "00010000" {
			continue
		}
		if id := paths[strings.Join(f[7:], " ")]; id != "" {
			sockets["socket:["+f[6]+"]"] = id
		}
	}
	return sockets
}

func workerOwner(worker int, sockets map[string]string) string {
	if worker <= 1 || len(sockets) == 0 {
		return ""
	}
	fdDir := "/proc/" + strconv.Itoa(worker) + "/fd"
	fds, _ := os.ReadDir(fdDir)
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
		if err == nil && sockets[target] != "" {
			return sockets[target]
		}
	}
	return ""
}

func (g *graph) monitor(ctx context.Context, dir string, sessions registry, updates chan state, ready chan struct{}) error {
	cmd := privateCommand(ctx, dir, "pw-dump", "-N", "-m")
	reader, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	batches := make(chan []object)
	g.wg.Go(func() {
		defer cmd.Wait()
		defer g.cancel()
		dec := json.NewDecoder(reader)
		for {
			var batch []object
			if dec.Decode(&batch) != nil {
				return
			}
			select {
			case batches <- batch:
			case <-ctx.Done():
				return
			}
		}
	})
	g.wg.Go(func() {
		t := make(topology)
		var prev state
		// Also recheck the session registry when an agent process exits or
		// opens audio before the worker handshake completes.
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		initialized := false
		for {
			select {
			case <-ctx.Done():
				return
			case batch := <-batches:
				t.update(batch)
			case <-tick.C:
			}
			if !t.ready() {
				if initialized {
					g.cancel()
					return
				}
				continue
			}
			if !initialized {
				initialized = true
				close(ready)
			}
			s := t.routes(sessions)
			if s.Warning != prev.Warning || !slices.Equal(s.Listening, prev.Listening) || !slices.Equal(s.Playing, prev.Playing) {
				latest(updates, s)
				prev = s
			}
		}
	})
	return nil
}
