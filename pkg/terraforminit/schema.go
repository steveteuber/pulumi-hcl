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
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/pulumi/pulumi-hcl/pkg/hcl/bridge"
	"github.com/pulumi/pulumi-hcl/pkg/hcl/packages"
	"github.com/pulumi/pulumi-hcl/pkg/hcl/transform"
	"github.com/pulumi/pulumi-terraform-bridge/v3/pkg/tfbridge"
	"github.com/pulumi/pulumi/pkg/v3/codegen"
	"github.com/pulumi/pulumi/pkg/v3/codegen/schema"
)

// maxNestingDepth bounds the expansion of object types. Deeper objects become
// `any`: large packages like kubernetes would otherwise produce a
// GetProviderSchema response that exceeds Terraform's gRPC message limit of
// 256 MB (about 1 GB for pulumi/kubernetes 4.x without the limit, 31 MB at
// depth 6).
const maxNestingDepth = 6

// ConvertPackage converts a Pulumi package schema to a Terraform provider
// schema, applying the naming rules of Pulumi HCL. A bridged provider's
// mapping, if any, replaces the schema of the resources and data sources that
// Pulumi HCL reads in Terraform layout, see mapping.go.
func ConvertPackage(pkg *schema.Package, mapping *tfbridge.ProviderInfo) (*tfprotov6.GetProviderSchemaResponse, error) {
	ref := pkg.Reference()
	resp := &tfprotov6.GetProviderSchemaResponse{
		ServerCapabilities: &tfprotov6.ServerCapabilities{PlanDestroy: true},
		Provider:           providerSchema(pkg),
		ResourceSchemas:    map[string]*tfprotov6.Schema{},
		DataSourceSchemas:  map[string]*tfprotov6.Schema{},
	}

	for _, res := range pkg.Resources {
		if res.IsProvider || strings.HasPrefix(res.Token, "pulumi:providers:") {
			continue
		}
		name, diags := packages.PulumiResourceTokenToHCL(ref, res.Token)
		if diags.HasErrors() {
			return nil, diags
		}
		if bm := bridge.ResourceBodyMapping(mapping, name); bm != nil {
			resp.ResourceSchemas[name] = withPulumiBlock(
				tfSchema(mapping.P.ResourcesMap().Get(name).Schema(), bm.Timeouts, doc(res.Comment), res.DeprecationMessage,
					descriptionsByAttribute(res.InputProperties, res.Properties)),
				"resource")
			continue
		}
		resp.ResourceSchemas[name] = withPulumiBlock(
			objectSchema(pkg, doc(res.Comment), res.DeprecationMessage, res.InputProperties, res.Properties), "resource")
	}

	for _, fn := range pkg.Functions {
		name, diags := packages.PulumiFunctionTokenToHCL(ref, fn.Token)
		if diags.HasErrors() {
			return nil, diags
		}
		var inputs, outputs []*schema.Property
		if fn.Inputs != nil {
			inputs = fn.Inputs.Properties
		}
		// A function can return a non-object type, which has no attributes.
		if obj, ok := fn.ReturnType.(*schema.ObjectType); ok {
			outputs = obj.Properties
		} else if fn.Outputs != nil {
			outputs = fn.Outputs.Properties
		}
		if bm := bridge.DataSourceBodyMapping(mapping, name); bm != nil {
			resp.DataSourceSchemas[name] = withPulumiBlock(
				tfSchema(mapping.P.DataSourcesMap().Get(name).Schema(), bm.Timeouts, doc(fn.Comment), fn.DeprecationMessage,
					descriptionsByAttribute(inputs, outputs)),
				"data")
			continue
		}
		resp.DataSourceSchemas[name] = withPulumiBlock(
			objectSchema(pkg, doc(fn.Comment), fn.DeprecationMessage, inputs, outputs), "data")
	}
	return resp, nil
}

// doc removes the code examples of other languages from a Pulumi description,
// which would otherwise show up in hovers of Terraform tooling.
func doc(description string) string {
	return codegen.FilterExamples(description, "hcl")
}

// providerSchema turns the package configuration into the provider block.
func providerSchema(pkg *schema.Package) *tfprotov6.Schema {
	block := &tfprotov6.SchemaBlock{}
	for _, p := range sortedProperties(pkg.Config) {
		block.Attributes = append(block.Attributes, attribute(pkg, p, flags{optional: true}, 0))
	}
	return withPulumiBlock(&tfprotov6.Schema{Block: block}, "provider")
}

// descriptionsByAttribute maps the attribute names of Pulumi properties to
// their descriptions.
func descriptionsByAttribute(propertyLists ...[]*schema.Property) map[string]string {
	descriptions := map[string]string{}
	for _, props := range propertyLists {
		for _, p := range props {
			if d := doc(p.Comment); d != "" {
				descriptions[transform.SnakeCaseFromPulumiCase(p.Name)] = d
			}
		}
	}
	return descriptions
}

func sortedProperties(props []*schema.Property) []*schema.Property {
	return slices.SortedFunc(slices.Values(props), func(a, b *schema.Property) int {
		return strings.Compare(a.Name, b.Name)
	})
}

// objectSchema builds a resource or data source schema. Required inputs are
// required, other inputs optional (and computed when also an output). Inputs
// that are no outputs cannot be referenced in Pulumi, so they are write-only.
// Output-only properties are computed.
func objectSchema(
	pkg *schema.Package, description, deprecation string, inputs, outputs []*schema.Property,
) *tfprotov6.Schema {
	block := &tfprotov6.SchemaBlock{
		Description:     description,
		DescriptionKind: tfprotov6.StringKindMarkdown,
		Deprecated:      deprecation != "",
	}

	outputByName := map[string]*schema.Property{}
	for _, o := range outputs {
		outputByName[o.Name] = o
	}
	inputByName := map[string]*schema.Property{}
	all := slices.Clone(inputs)
	for _, in := range inputs {
		inputByName[in.Name] = in
	}
	for _, o := range outputs {
		if _, ok := inputByName[o.Name]; !ok {
			all = append(all, o)
		}
	}

	seen := map[string]bool{}
	for _, p := range sortedProperties(all) {
		var attr *tfprotov6.SchemaAttribute
		if _, isInput := inputByName[p.Name]; isInput {
			_, isOutput := outputByName[p.Name]
			required := p.IsRequired()
			attr = attribute(pkg, p, flags{
				required:  required,
				optional:  !required,
				computed:  !required && isOutput,
				writeOnly: !isOutput,
			}, 0)
		} else {
			attr = attribute(pkg, p, flags{computed: true}, 0)
		}
		if seen[attr.Name] {
			continue
		}
		seen[attr.Name] = true
		block.Attributes = append(block.Attributes, attr)
	}
	return &tfprotov6.Schema{Block: block}
}

type flags struct {
	required, optional, computed bool
	// writeOnly marks inputs that are not outputs of the resource.
	writeOnly bool
}

func attribute(pkg *schema.Package, p *schema.Property, f flags, depth int) *tfprotov6.SchemaAttribute {
	attr := &tfprotov6.SchemaAttribute{
		Name:               transform.SnakeCaseFromPulumiCase(p.Name),
		Description:        doc(p.Comment),
		DescriptionKind:    tfprotov6.StringKindMarkdown,
		Required:           f.required,
		Optional:           f.optional,
		Computed:           f.computed,
		WriteOnly:          f.writeOnly,
		Sensitive:          p.Secret,
		Deprecated:         p.DeprecationMessage != "",
		DeprecationMessage: p.DeprecationMessage,
	}
	if nested := nestedType(pkg, p.Type, f, depth); nested != nil {
		attr.NestedType = nested
	} else {
		attr.Type = tfType(pkg, p.Type, map[string]bool{}, depth)
	}
	return attr
}

// unwrap removes the input and optional wrappers of a type.
func unwrap(t schema.Type) schema.Type {
	for {
		switch w := t.(type) {
		case *schema.InputType:
			t = w.ElementType
		case *schema.OptionalType:
			t = w.ElementType
		default:
			return t
		}
	}
}

// localObject returns the object type if it belongs to the package itself;
// references into other packages are not expanded.
func localObject(pkg *schema.Package, t schema.Type) (*schema.ObjectType, bool) {
	obj, ok := t.(*schema.ObjectType)
	if !ok || obj.PackageReference == nil || obj.PackageReference.Name() != pkg.Name {
		return nil, false
	}
	return obj, true
}

// nestedType expands object types (and lists and maps of them) into nested
// attributes, so that completion also works inside `attr = { ... }`.
func nestedType(pkg *schema.Package, t schema.Type, f flags, depth int) *tfprotov6.SchemaObject {
	if depth >= maxNestingDepth {
		return nil
	}
	nesting := tfprotov6.SchemaObjectNestingModeSingle
	t = unwrap(t)
	switch c := t.(type) {
	case *schema.ArrayType:
		nesting, t = tfprotov6.SchemaObjectNestingModeList, unwrap(c.ElementType)
	case *schema.MapType:
		nesting, t = tfprotov6.SchemaObjectNestingModeMap, unwrap(c.ElementType)
	}
	obj, ok := localObject(pkg, t)
	if !ok || len(obj.Properties) == 0 {
		return nil
	}

	nested := &tfprotov6.SchemaObject{Nesting: nesting}
	for _, p := range sortedProperties(obj.Properties) {
		inner := flags{computed: true}
		if !f.computed || f.optional {
			required := p.IsRequired()
			inner = flags{required: required, optional: !required}
		}
		nested.Attributes = append(nested.Attributes, attribute(pkg, p, inner, depth+1))
	}
	return nested
}

// tfType maps a Pulumi type to a Terraform type. Enums use their underlying
// primitive, anything Terraform cannot express (any, assets, resources,
// unions, cross-package references) becomes dynamic.
func tfType(pkg *schema.Package, t schema.Type, visiting map[string]bool, depth int) tftypes.Type {
	t = unwrap(t)
	switch c := t.(type) {
	case *schema.ArrayType:
		return tftypes.List{ElementType: tfType(pkg, c.ElementType, visiting, depth)}
	case *schema.MapType:
		return tftypes.Map{ElementType: tfType(pkg, c.ElementType, visiting, depth)}
	case *schema.EnumType:
		return tfType(pkg, c.ElementType, visiting, depth)
	case *schema.ObjectType:
		obj, ok := localObject(pkg, c)
		if !ok || visiting[obj.Token] || depth >= maxNestingDepth {
			return tftypes.DynamicPseudoType
		}
		visiting[obj.Token] = true
		defer delete(visiting, obj.Token)
		attrs := map[string]tftypes.Type{}
		optional := map[string]struct{}{}
		for _, p := range obj.Properties {
			name := transform.SnakeCaseFromPulumiCase(p.Name)
			attrs[name] = tfType(pkg, p.Type, visiting, depth+1)
			if !p.IsRequired() {
				optional[name] = struct{}{}
			}
		}
		return tftypes.Object{AttributeTypes: attrs, OptionalAttributes: optional}
	}
	switch t {
	case schema.StringType:
		return tftypes.String
	case schema.IntType, schema.NumberType:
		return tftypes.Number
	case schema.BoolType:
		return tftypes.Bool
	}
	return tftypes.DynamicPseudoType
}
