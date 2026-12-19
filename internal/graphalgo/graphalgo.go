package graphalgo

import (
	"container/heap"
	"math"
	"sort"
)

// Edge represents a weighted edge in an undirected graph.
type Edge struct {
	To int
	W  float64
}

// Louvain runs deterministic multi-level Louvain modularity maximization on an
// undirected weighted graph with resolution parameter gamma.
func Louvain(n int, adj [][]Edge, gamma float64) []int {
	if n <= 0 {
		return nil
	}
	if n == 1 {
		return []int{0}
	}
	if gamma <= 0 {
		gamma = 1.0
	}

	curN := n
	curAdj := make([]map[int]float64, n)
	for i := 0; i < n; i++ {
		curAdj[i] = make(map[int]float64, len(adj[i]))
	}
	for u := 0; u < n; u++ {
		for _, e := range adj[u] {
			if e.To < 0 || e.To >= n || e.W <= 0 {
				continue
			}
			curAdj[u][e.To] += e.W
		}
	}

	origToCur := make([]int, n)
	for i := 0; i < n; i++ {
		origToCur[i] = i
	}

	for level := 0; level < 8; level++ {
		deg := make([]float64, curN)
		var twoM float64
		for u := 0; u < curN; u++ {
			var d float64
			for _, w := range curAdj[u] {
				d += w
			}
			deg[u] = d
			twoM += d
		}
		if twoM <= 1e-12 {
			break
		}

		comm := make([]int, curN)
		sigmaTot := make([]float64, curN)
		for i := 0; i < curN; i++ {
			comm[i] = i
			sigmaTot[i] = deg[i]
		}

		anyMove := false
		for pass := 0; pass < 24; pass++ {
			moved := false
			for u := 0; u < curN; u++ {
				ku := deg[u]
				if ku <= 0 {
					continue
				}
				oldC := comm[u]
				sigmaTot[oldC] -= ku

				cWeights := make(map[int]float64, len(curAdj[u])+1)
				cWeights[oldC] = 0
				for v, w := range curAdj[u] {
					if v == u {
						continue
					}
					cWeights[comm[v]] += w
				}

				bestC := oldC
				bestGain := 0.0
				baseTerm := cWeights[oldC] - gamma*sigmaTot[oldC]*ku/twoM

				candComms := make([]int, 0, len(cWeights))
				for c := range cWeights {
					candComms = append(candComms, c)
				}
				sort.Ints(candComms)

				for _, c := range candComms {
					if c == oldC {
						continue
					}
					gain := (cWeights[c] - gamma*sigmaTot[c]*ku/twoM) - baseTerm
					if gain > bestGain+1e-9 {
						bestGain = gain
						bestC = c
					}
				}
				comm[u] = bestC
				sigmaTot[bestC] += ku
				if bestC != oldC {
					moved = true
					anyMove = true
				}
			}
			if !moved {
				break
			}
		}

		if !anyMove {
			break
		}

		remap := make(map[int]int, curN)
		nextN := 0
		for i := 0; i < curN; i++ {
			c := comm[i]
			id, ok := remap[c]
			if !ok {
				id = nextN
				remap[c] = id
				nextN++
			}
			comm[i] = id
		}
		for i := 0; i < n; i++ {
			origToCur[i] = comm[origToCur[i]]
		}
		if nextN >= curN {
			break
		}

		nextAdj := make([]map[int]float64, nextN)
		for i := 0; i < nextN; i++ {
			nextAdj[i] = make(map[int]float64)
		}
		for u := 0; u < curN; u++ {
			cu := comm[u]
			for v, w := range curAdj[u] {
				nextAdj[cu][comm[v]] += w
			}
		}
		curN = nextN
		curAdj = nextAdj
	}

	return origToCur
}

type pqItem struct {
	node int
	dist float64
}

type pqHeap []pqItem

func (h pqHeap) Len() int           { return len(h) }
func (h pqHeap) Less(i, j int) bool { return h[i].dist < h[j].dist }
func (h pqHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *pqHeap) Push(x any)        { *h = append(*h, x.(pqItem)) }
func (h *pqHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// BrandesBetweenness computes exact weighted normalized Brandes betweenness
// centrality on an undirected graph where higher edge weight means shorter
// path distance (1/W).
func BrandesBetweenness(n int, adj [][]Edge) []float64 {
	bc := make([]float64, n)
	if n < 3 {
		return bc
	}
	const eps = 1e-9

	for s := 0; s < n; s++ {
		if len(adj[s]) == 0 {
			continue
		}
		stack := make([]int, 0, n)
		pred := make([][]int, n)
		sigma := make([]float64, n)
		dist := make([]float64, n)
		for i := 0; i < n; i++ {
			dist[i] = math.Inf(1)
		}
		sigma[s] = 1.0
		dist[s] = 0.0

		h := &pqHeap{{node: s, dist: 0.0}}
		heap.Init(h)

		for h.Len() > 0 {
			cur := heap.Pop(h).(pqItem)
			v := cur.node
			if cur.dist > dist[v]+eps {
				continue
			}
			stack = append(stack, v)
			for _, e := range adj[v] {
				if e.W <= 0 || e.To < 0 || e.To >= n {
					continue
				}
				alt := dist[v] + 1.0/e.W
				if alt < dist[e.To]-eps {
					dist[e.To] = alt
					pred[e.To] = append(pred[e.To][:0], v)
					sigma[e.To] = sigma[v]
					heap.Push(h, pqItem{node: e.To, dist: alt})
				} else if math.Abs(alt-dist[e.To]) <= eps {
					sigma[e.To] += sigma[v]
					pred[e.To] = append(pred[e.To], v)
				}
			}
		}

		delta := make([]float64, n)
		for i := len(stack) - 1; i >= 0; i-- {
			w := stack[i]
			for _, v := range pred[w] {
				if sigma[w] > 0 {
					delta[v] += (sigma[v] / sigma[w]) * (1.0 + delta[w])
				}
			}
			if w != s {
				bc[w] += delta[w]
			}
		}
	}

	norm := float64((n - 1) * (n - 2))
	if norm > 0 {
		for i := range bc {
			bc[i] /= norm
		}
	}
	return bc
}
