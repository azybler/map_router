package routing

import (
	"math"
	"testing"

	"github.com/azybler/map_router/pkg/ch"
	"github.com/azybler/map_router/pkg/graph"
	osmparser "github.com/azybler/map_router/pkg/osm"
)

// highwayPoint returns a point beside dividedHighway: x blocks (~100 m) east of
// its west end, 1 m outside the carriageway asked for.
func highwayPoint(north bool, x float64) LatLng {
	p := LatLng{Lat: 3.00000 - 0.00001, Lng: 101.60000 + x*0.00090}
	if north {
		p.Lat = 3.00010 + 0.00001
	}
	return p
}

func routeMeters(t *testing.T, e *Engine, from, to LatLng) float64 {
	t.Helper()
	res, err := e.Route(t.Context(), from, to)
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	assertDistanceEqualsPolyline(t, res)
	return res.TotalDistanceMeters
}

func TestRouteKeepsToTheNearestCarriageway(t *testing.T) {
	g := graph.Build(dividedHighway())
	e := NewEngine(ch.Contract(g), g)

	// Eastbound side to the point opposite: 1.5 blocks east, the U-turn link, 1.5
	// blocks back. Crossing the median would be 0-11 m.
	got := routeMeters(t, e, highwayPoint(false, 1.5), highwayPoint(true, 1.5))
	if math.Abs(got-311) > 5 {
		t.Errorf("route to the opposite side = %.0f m, want ~311 m by the U-turn", got)
	}
}

func TestRouteFallsBackToFartherRoads(t *testing.T) {
	g := graph.Build(dividedHighway())
	e := NewEngine(ch.Contract(g), g)

	// The westbound side ends in a dead end, so a start there has no route; the
	// eastbound side, ~11 m off, does.
	got := routeMeters(t, e, highwayPoint(true, 0.5), highwayPoint(false, 2.5))
	if math.Abs(got-200) > 5 {
		t.Errorf("route = %.0f m, want ~200 m along the eastbound side", got)
	}
}

func TestRouteAlongOneSegmentIsDirect(t *testing.T) {
	highway := graph.Build(dividedHighway())
	oneWay := NewEngine(ch.Contract(highway), highway)
	street := graph.Build(twoWayStreet())
	twoWay := NewEngine(ch.Contract(street), street)

	for _, tc := range []struct {
		name     string
		e        *Engine
		from, to float64
		want     float64
	}{
		{"one-way, same point", oneWay, 1.5, 1.5, 0},
		{"one-way, ahead", oneWay, 1.25, 1.75, 50},
		{"one-way, 2 m behind", oneWay, 1.50, 1.48, 0},
		{"two-way, same point", twoWay, 0.4, 0.4, 0},
		{"two-way, ahead", twoWay, 0.25, 0.75, 50},
		{"two-way, behind", twoWay, 0.75, 0.25, 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, to := highwayPoint(false, tc.from), highwayPoint(false, tc.to)
			if got := routeMeters(t, tc.e, from, to); math.Abs(got-tc.want) > 1 {
				t.Errorf("route = %.1f m, want %.0f m", got, tc.want)
			}
		})
	}
}

// Behind the start on a one-way the route goes round, however near the end is.
func TestRouteAgainstOneWayGoesAround(t *testing.T) {
	p := dividedHighway()
	// A link at the west end makes the two carriageways a loop.
	p.Edges = append(p.Edges, osmparser.RawEdge{FromNodeID: 13, ToNodeID: 20, Weight: 1100})
	g := graph.Build(p)
	e := NewEngine(ch.Contract(g), g)

	got := routeMeters(t, e, highwayPoint(false, 1.6), highwayPoint(false, 1.4))
	if math.Abs(got-602) > 5 {
		t.Errorf("route to a point 20 m behind = %.0f m, want ~602 m round the loop", got)
	}
}

func TestNearestRoads(t *testing.T) {
	at := func(dists ...float64) []SnapResult {
		var out []SnapResult
		for _, d := range dists {
			out = append(out, SnapResult{Dist: d})
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		cands []SnapResult
		want  int
	}{
		{"none", nil, 0},
		{"one", at(40), 1},
		{"junction", at(5, 5, 5), 3},
		{"within the band", at(5, 5+nearestRoadBandMeters, 5.1+nearestRoadBandMeters), 2},
		{"opposite carriageway", at(1, 16), 1},
	} {
		if got := NearestRoads(tc.cands); len(got) != tc.want {
			t.Errorf("%s: kept %d roads, want %d", tc.name, len(got), tc.want)
		}
	}
}
