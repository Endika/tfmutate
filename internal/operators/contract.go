package operators

import "github.com/Endika/tfmutate/internal/domain"

// contractOperators returns the contract group.
func contractOperators() []domain.Operator {
	return []domain.Operator{
		BlockRemoval{Keywords: []string{"postcondition"}},
		BlockRemoval{Keywords: []string{"check"}, Scope: Scope{TopLevel: true}},
		BlockRemoval{Keywords: []string{"assert"}, Scope: Scope{Parent: "check", KeepLast: true}},
		SecurityFlip{Attrs: []string{"nullable"}, Label: "flip nullable", Blocks: []string{"variable"}},
	}
}
