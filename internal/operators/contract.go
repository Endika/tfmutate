package operators

import "github.com/Endika/tfmutate/internal/domain"

// contractSpecs returns the contract group of the catalog.
func contractSpecs() []Spec {
	return []Spec{
		{
			Name: "remove_postcondition", Group: GroupContract, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return BlockRemoval{Keywords: []string{"postcondition"}}
			},
		},
		{
			Name: "remove_check", Group: GroupContract, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return BlockRemoval{Keywords: []string{"check"}, Scope: Scope{TopLevel: true}}
			},
		},
		{
			Name: "remove_assert", Group: GroupContract, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return BlockRemoval{Keywords: []string{"assert"}, Scope: Scope{Parent: "check", KeepLast: true}}
			},
		},
		{
			Name: "flip_nullable", Group: GroupContract, OnByDefault: true,
			Build: func(Settings) domain.Operator {
				return SecurityFlip{
					Attrs: []string{"nullable"}, Label: "flip nullable", Blocks: []string{"variable"},
				}
			},
		},
	}
}
