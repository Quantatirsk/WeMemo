package kg

import "wememo/internal/graphalgo"

type weightedEdge = graphalgo.Edge

func dotProduct(a, b []float64) float64 {
	n := min(len(a), len(b))
	var sum float64
	for i := 0; i < n; i++ {
		sum += a[i] * b[i]
	}
	return sum
}

func asFloat64Slice(v any) []float64 {
	switch x := v.(type) {
	case []any:
		out := make([]float64, 0, len(x))
		for _, item := range x {
			out = append(out, asFloat64(item))
		}
		return out
	case []float64:
		return append([]float64(nil), x...)
	case map[string]any:
		if vals, ok := x["values"]; ok {
			return asFloat64Slice(vals)
		}
		if vals, ok := x["_value"]; ok {
			return asFloat64Slice(vals)
		}
	}
	return nil
}

func louvainCluster(n int, adj [][]weightedEdge, gamma float64) []int {
	return graphalgo.Louvain(n, adj, gamma)
}

func brandesBetweenness(n int, adj [][]weightedEdge) []float64 {
	return graphalgo.BrandesBetweenness(n, adj)
}

// sphericalKMeans performs deterministic farthest-first K-Means++ initialization + cosine Lloyd iterations
// on unit-normalized vectors.
func sphericalKMeans(vecs [][]float64, k, maxIter int) ([]int, [][]float64) {
	n := len(vecs)
	if n == 0 {
		return nil, nil
	}
	dim := len(vecs[0])
	if k <= 1 || n <= 1 {
		assign := make([]int, n)
		sum := make([]float64, dim)
		for i := 0; i < n; i++ {
			for d := 0; d < dim; d++ {
				sum[d] += vecs[i][d]
			}
		}
		return assign, [][]float64{normalizeVec(sum, 0)}
	}
	if k > n {
		k = n
	}

	centroids := make([][]float64, 0, k)
	centroids = append(centroids, append([]float64(nil), vecs[0]...))
	for len(centroids) < k {
		bestIdx := 0
		bestDist := -1.0
		for i := 0; i < n; i++ {
			minDist := 2.0
			for _, c := range centroids {
				d := 1.0 - dotProduct(vecs[i], c)
				if d < minDist {
					minDist = d
				}
			}
			if minDist > bestDist {
				bestDist = minDist
				bestIdx = i
			}
		}
		centroids = append(centroids, append([]float64(nil), vecs[bestIdx]...))
	}

	assign := make([]int, n)
	for iter := 0; iter < maxIter; iter++ {
		changed := false
		for i := 0; i < n; i++ {
			bestC := 0
			bestSim := -2.0
			for c := 0; c < k; c++ {
				sim := dotProduct(vecs[i], centroids[c])
				if sim > bestSim {
					bestSim = sim
					bestC = c
				}
			}
			if assign[i] != bestC {
				assign[i] = bestC
				changed = true
			}
		}
		if !changed && iter > 0 {
			break
		}
		sums := make([][]float64, k)
		counts := make([]int, k)
		for c := 0; c < k; c++ {
			sums[c] = make([]float64, dim)
		}
		for i := 0; i < n; i++ {
			c := assign[i]
			counts[c]++
			for d := 0; d < dim; d++ {
				sums[c][d] += vecs[i][d]
			}
		}
		for c := 0; c < k; c++ {
			if counts[c] > 0 {
				centroids[c] = normalizeVec(sums[c], 0)
			}
		}
	}
	return assign, centroids
}
