package analysis

import (
	"fmt"

	"github.com/magnobit/quell/internal/parser"
)

type MeasurementGroup struct {
	Basis map[int]string `json:"basis"`
	Terms []int          `json:"terms"`
}

// MeasurementGroups partitions a Pauli sum into qubit-wise commuting groups.
// Terms in each group can share a tensor product of single-qubit measurements.
func (m *Model) MeasurementGroups(name string) ([]MeasurementGroup, error) {
	obs := m.observable(name)
	if obs == nil {
		return nil, fmt.Errorf("unknown observable %q", name)
	}
	var groups []MeasurementGroup
	for i, term := range obs.Terms {
		basis, err := termBasis(term.Ops)
		if err != nil {
			return nil, err
		}
		placed := false
		for j := range groups {
			group := &groups[j]
			compatible := true
			for q, axis := range basis {
				if a := group.Basis[q]; a != "" && a != axis {
					compatible = false
					break
				}
			}
			if !compatible {
				continue
			}
			for q, axis := range basis {
				group.Basis[q] = axis
			}
			group.Terms = append(group.Terms, i)
			placed = true
			break
		}
		if !placed {
			groups = append(groups, MeasurementGroup{basis, []int{i}})
		}
	}
	return groups, nil
}

func termBasis(ops []parser.PauliOp) (map[int]string, error) {
	basis := make(map[int]string, len(ops))
	for _, op := range ops {
		if _, ok := basis[op.Qubit]; ok {
			return nil, fmt.Errorf("measurement grouping requires one Pauli per qubit per term")
		}
		basis[op.Qubit] = op.Axis
	}
	return basis, nil
}
