package graph

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/paulmach/osm"
)

// NodeDelays is the time, in the graph's weight units (ms), a car loses
// passing through a node: a junction, a traffic signal or a toll booth.
//
// Without them the router prices a road only by its length and speed, so a
// tertiary street with a side road every 50 m costs the same per kilometre as
// one with none, and it threads routes through dense street grids that Google
// avoids. Calibrated on Google's routes for real delivery trips (speeds.json).
type NodeDelays struct {
	// A junction is a node joining three or more neighbours. Its delay depends
	// on how the road a car arrives on ranks (osm.ClassRank) against the
	// biggest other road there.
	JunctionMajor uint32 // the arriving road outranks every other road there
	JunctionEqual uint32 // the biggest other road ranks the same
	JunctionMinor uint32 // a bigger road crosses or joins it

	// Signal is charged on entering a node tagged highway=traffic_signals,
	// junction or not: OSM usually puts the signal on each approach's stop
	// line rather than on the junction node itself.
	Signal uint32

	// TollBooth is charged on entering a node tagged barrier=toll_booth.
	TollBooth uint32

	// Approach adjusts what the rules above charge on a single approach to a
	// node: the edge from one OSM node to the next along a way, by key. The
	// total is floored at no delay. Learned from Google's routes.
	Approach map[ApproachKey]int32
}

// ApproachKey names a graph edge by its OSM endpoints and way.
type ApproachKey struct {
	From, To osm.NodeID
	Way      osm.WayID
}

// maxApproachDelayS bounds an approach delay, so a typo can't make a
// junction impassable or wrap a weight.
const maxApproachDelayS = 600

// LoadApproachDelays reads a JSON {"<from node>:<to node>:<way id>": seconds}
// file of per-approach delay corrections and returns them in ms, keyed for
// NodeDelays.Approach.
func LoadApproachDelays(path string) (map[ApproachKey]int32, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m map[string]float64
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := make(map[ApproachKey]int32, len(m))
	for k, sec := range m {
		parts := strings.Split(k, ":")
		var ids [3]int64
		ok := len(parts) == 3
		for i := 0; ok && i < 3; i++ {
			ids[i], err = strconv.ParseInt(parts[i], 10, 64)
			ok = err == nil
		}
		if !ok {
			return nil, fmt.Errorf("%s: bad key %q; want <from node>:<to node>:<way id>", path, k)
		}
		if math.Abs(sec) > maxApproachDelayS {
			return nil, fmt.Errorf("%s: %q has delay %v s; must be within ±%d", path, k, sec, maxApproachDelayS)
		}
		key := ApproachKey{From: osm.NodeID(ids[0]), To: osm.NodeID(ids[1]), Way: osm.WayID(ids[2])}
		out[key] = int32(math.Round(sec * 1000))
	}
	return out, nil
}

// IsZero reports whether d adds no delay anywhere.
func (d NodeDelays) IsZero() bool {
	return d.JunctionMajor == 0 && d.JunctionEqual == 0 && d.JunctionMinor == 0 &&
		d.Signal == 0 && d.TollBooth == 0 && len(d.Approach) == 0
}

// AddNodeDelays adds d to the weight of every edge that enters a junction, a
// traffic signal or a toll booth, or has an Approach entry, so a route pays
// it once per such node it passes through. It needs Build's EdgeWay,
// EdgeClass, EdgeToSignal, EdgeToToll and NodeOSM (an edge's own way is not
// an "other road", which keeps a road continuing through a junction from
// ranking against itself), and must run before FilterBridgingRestricted,
// which drops them. Returns the number of edges delayed.
func AddNodeDelays(g *Graph, d NodeDelays) int {
	if g.EdgeWay == nil || g.EdgeClass == nil || g.NumEdges == 0 {
		return 0
	}
	n := g.NumNodes
	delay := make([]uint32, g.NumEdges)
	charge := func(e uint32, ms uint32) {
		delay[e] = addSat(delay[e], ms)
	}
	for e := range g.NumEdges {
		if g.EdgeToSignal != nil && g.EdgeToSignal[e] {
			charge(e, d.Signal)
		}
		if g.EdgeToToll != nil && g.EdgeToToll[e] {
			charge(e, d.TollBooth)
		}
	}

	// Incoming edges per node.
	tail := make([]uint32, g.NumEdges)
	for u := uint32(0); u < n; u++ {
		for e := g.FirstOut[u]; e < g.FirstOut[u+1]; e++ {
			tail[e] = u
		}
	}
	inFirst := make([]uint32, n+1)
	for _, v := range g.Head {
		inFirst[v+1]++
	}
	for i := uint32(1); i <= n; i++ {
		inFirst[i] += inFirst[i-1]
	}
	inEdge := make([]uint32, g.NumEdges)
	pos := make([]uint32, n)
	copy(pos, inFirst[:n])
	for e, v := range g.Head {
		inEdge[pos[v]] = uint32(e)
		pos[v]++
	}

	neighbours := make(map[uint32]struct{}, 8)
	for x := uint32(0); x < n; x++ {
		clear(neighbours)
		for e := g.FirstOut[x]; e < g.FirstOut[x+1]; e++ {
			neighbours[g.Head[e]] = struct{}{}
		}
		for i := inFirst[x]; i < inFirst[x+1]; i++ {
			neighbours[tail[inEdge[i]]] = struct{}{}
		}
		if len(neighbours) < 3 {
			continue
		}
		for i := inFirst[x]; i < inFirst[x+1]; i++ {
			e := inEdge[i]
			way, rank := g.EdgeWay[e], int(g.EdgeClass[e])
			other := -1
			for f := g.FirstOut[x]; f < g.FirstOut[x+1]; f++ {
				if g.EdgeWay[f] != way && int(g.EdgeClass[f]) > other {
					other = int(g.EdgeClass[f])
				}
			}
			for j := inFirst[x]; j < inFirst[x+1]; j++ {
				f := inEdge[j]
				if g.EdgeWay[f] != way && int(g.EdgeClass[f]) > other {
					other = int(g.EdgeClass[f])
				}
			}
			switch {
			case other < rank:
				charge(e, d.JunctionMajor)
			case other == rank:
				charge(e, d.JunctionEqual)
			default:
				charge(e, d.JunctionMinor)
			}
		}
	}

	if len(d.Approach) > 0 && g.NodeOSM != nil {
		for e := range g.NumEdges {
			k := ApproachKey{From: g.NodeOSM[tail[e]], To: g.NodeOSM[g.Head[e]], Way: g.EdgeWay[e]}
			if a, ok := d.Approach[k]; ok {
				delay[e] = uint32(max(0, int64(delay[e])+int64(a)))
			}
		}
	}

	count := 0
	for e, ms := range delay {
		if ms != 0 {
			g.Weight[e] = addSat(g.Weight[e], ms)
			count++
		}
	}
	return count
}

// CountApproaches reports how many of the keys in m name an edge of g. It
// needs Build's NodeOSM and EdgeWay.
func CountApproaches(g *Graph, m map[ApproachKey]int32) int {
	if g.NodeOSM == nil || g.EdgeWay == nil {
		return 0
	}
	found := 0
	for u := uint32(0); u < g.NumNodes; u++ {
		for e := g.FirstOut[u]; e < g.FirstOut[u+1]; e++ {
			if _, ok := m[ApproachKey{From: g.NodeOSM[u], To: g.NodeOSM[g.Head[e]], Way: g.EdgeWay[e]}]; ok {
				found++
			}
		}
	}
	return found
}
