// Copyright 2026, Pulumi Corporation.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package terraforminit

import (
	"slices"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	shim "github.com/pulumi/pulumi-terraform-bridge/v3/pkg/tfshim"
)

// The functions below build the schema of a resource or data source of a
// bridged provider in Terraform layout from its Terraform schema (the bridge
// mapping), which is how Pulumi HCL reads it, see BodyMapping in
// github.com/pulumi/pulumi-hcl/pkg/hcl/bridge: e.g. `statement` blocks instead
// of a `statements` list.

// tfSchema builds a resource or data source schema in Terraform layout.
// timeouts are the operations with a timeout, descriptions maps attribute
// names to the descriptions of the Pulumi schema, which the mapping does not
// carry.
func tfSchema(
	sm shim.SchemaMap, timeouts []string, description, deprecation string, descriptions map[string]string,
) *tfprotov6.Schema {
	block := tfBlock(sm, descriptions)
	block.Description = description
	block.DescriptionKind = tfprotov6.StringKindMarkdown
	block.Deprecated = deprecation != ""

	if _, ok := sm.GetOk("id"); !ok {
		block.Attributes = append(block.Attributes, &tfprotov6.SchemaAttribute{
			Name: "id", Type: tftypes.String, Optional: true, Computed: true,
		})
	}
	if _, ok := sm.GetOk("timeouts"); !ok && len(timeouts) > 0 {
		t := &tfprotov6.SchemaBlock{}
		for _, op := range timeouts {
			t.Attributes = append(t.Attributes, &tfprotov6.SchemaAttribute{Name: op, Type: tftypes.String, Optional: true})
		}
		block.BlockTypes = append(block.BlockTypes, &tfprotov6.SchemaNestedBlock{
			TypeName: "timeouts", Block: t, Nesting: tfprotov6.SchemaNestedBlockNestingModeSingle,
		})
	}
	return &tfprotov6.Schema{Block: block}
}

func fieldNames(sm shim.SchemaMap) []string {
	var names []string
	sm.Range(func(name string, _ shim.Schema) bool {
		names = append(names, name)
		return true
	})
	slices.Sort(names)
	return names
}

func tfBlock(sm shim.SchemaMap, descriptions map[string]string) *tfprotov6.SchemaBlock {
	block := &tfprotov6.SchemaBlock{}
	for _, name := range fieldNames(sm) {
		f := sm.Get(name)
		res, hasResource := f.Elem().(shim.Resource)
		switch {
		case (f.Type() == shim.TypeList || f.Type() == shim.TypeSet) && hasResource:
			// TypeList/TypeSet with a Resource element: a nested block.
			nesting := tfprotov6.SchemaNestedBlockNestingModeList
			if f.Type() == shim.TypeSet {
				nesting = tfprotov6.SchemaNestedBlockNestingModeSet
			}
			block.BlockTypes = append(block.BlockTypes, &tfprotov6.SchemaNestedBlock{
				TypeName: name,
				Block:    tfBlock(res.Schema(), nil),
				Nesting:  nesting,
				MinItems: int64(f.MinItems()),
				MaxItems: int64(f.MaxItems()),
			})
		case name == "timeouts" && f.Type() == shim.TypeMap && hasResource:
			// The plugin framework's timeouts are written as a block.
			block.BlockTypes = append(block.BlockTypes, &tfprotov6.SchemaNestedBlock{
				TypeName: name,
				Block:    tfBlock(res.Schema(), nil),
				Nesting:  tfprotov6.SchemaNestedBlockNestingModeSingle,
			})
		default:
			block.Attributes = append(block.Attributes, tfAttribute(name, f, descriptions[name]))
		}
	}
	return block
}

func tfAttribute(name string, f shim.Schema, description string) *tfprotov6.SchemaAttribute {
	attr := &tfprotov6.SchemaAttribute{
		Name:               name,
		Description:        description,
		DescriptionKind:    tfprotov6.StringKindMarkdown,
		Required:           f.Required(),
		Optional:           f.Optional(),
		Computed:           f.Computed() && !f.Required(),
		Sensitive:          f.Sensitive(),
		Deprecated:         f.Deprecated() != "",
		DeprecationMessage: f.Deprecated(),
	}
	if !attr.Required && !attr.Optional && !attr.Computed {
		attr.Optional = true
	}
	if obj := objectFields(f); obj != nil {
		// An object-typed attribute (a plugin framework single nested
		// attribute), written as `name = { ... }`.
		attr.NestedType = &tfprotov6.SchemaObject{
			Nesting:    tfprotov6.SchemaObjectNestingModeSingle,
			Attributes: tfBlock(obj, nil).Attributes,
		}
		return attr
	}
	attr.Type = tfFieldType(f)
	return attr
}

// objectFields returns the fields of an object type, which tfshim encodes as
// Schema{Type: Map, Elem: Resource}.
func objectFields(f shim.Schema) shim.SchemaMap {
	if res, ok := f.Elem().(shim.Resource); ok && f.Type() == shim.TypeMap {
		return res.Schema()
	}
	return nil
}

func objectType(fields shim.SchemaMap) tftypes.Type {
	attrs := map[string]tftypes.Type{}
	optional := map[string]struct{}{}
	fields.Range(func(name string, field shim.Schema) bool {
		attrs[name] = tfFieldType(field)
		if !field.Required() {
			optional[name] = struct{}{}
		}
		return true
	})
	return tftypes.Object{AttributeTypes: attrs, OptionalAttributes: optional}
}

func tfFieldType(f shim.Schema) tftypes.Type {
	if obj := objectFields(f); obj != nil {
		return objectType(obj)
	}
	elem := func() tftypes.Type {
		switch e := f.Elem().(type) {
		case shim.Resource:
			return objectType(e.Schema())
		case shim.Schema:
			return tfFieldType(e)
		default:
			return tftypes.String
		}
	}
	switch f.Type() {
	case shim.TypeBool:
		return tftypes.Bool
	case shim.TypeInt, shim.TypeFloat:
		return tftypes.Number
	case shim.TypeList:
		return tftypes.List{ElementType: elem()}
	case shim.TypeSet:
		return tftypes.Set{ElementType: elem()}
	case shim.TypeMap:
		return tftypes.Map{ElementType: elem()}
	default:
		return tftypes.String
	}
}
