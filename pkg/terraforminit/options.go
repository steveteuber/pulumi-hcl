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
	"fmt"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/pulumi/pulumi-hcl/pkg/hcl/parser"
)

// pulumiOption describes one attribute of the nested `pulumi` block. The set of
// attributes of each block comes from the parser (see parser.PulumiOptionNames),
// so the schema cannot drift from what Pulumi HCL accepts; the descriptions are
// those of docs/language-reference.md.
type pulumiOption struct {
	typ         tftypes.Type
	description string
}

var pulumiOptions = map[string]pulumiOption{
	"name":                      {tftypes.String, "Override the Pulumi logical name."},
	"parent":                    {tftypes.DynamicPseudoType, "Parent resource for component hierarchy, e.g. `module.my_component`."},
	"additional_secret_outputs": {tftypes.DynamicPseudoType, "Output properties to encrypt in state, as bare attribute names like `[password]`."},
	"protect":                   {tftypes.Bool, "Mark the resource protected in state; deleting it requires unprotecting first."},
	"retain_on_delete":          {tftypes.Bool, "Keep the cloud resource when removed from the program."},
	"deleted_with":              {tftypes.DynamicPseudoType, "Cascade deletion when the referenced resource is deleted."},
	"replace_with":              {tftypes.DynamicPseudoType, "Resources whose replacement triggers replacement of this one."},
	"hide_diffs":                {tftypes.DynamicPseudoType, "Attributes whose diffs should not be displayed, as bare attribute names."},
	"replace_on_changes":        {tftypes.DynamicPseudoType, "Attributes that force replacement when changed, as bare attribute names."},
	"import_id":                 {tftypes.String, "Cloud resource ID to import."},
	"aliases": {
		tftypes.DynamicPseudoType,
		"Previous identities for this resource (used during renames): URN strings or objects like `{ name = \"old-name\" }`.",
	},
	"version":             {tftypes.String, "Provider plugin version."},
	"plugin_download_url": {tftypes.String, "URL to download the provider plugin from."},
	"env_var_mappings":    {tftypes.DynamicPseudoType, "Environment variable remappings for the provider."},
}

// pulumiBlock builds the optional, single `pulumi` block for a block kind
// accepted by parser.PulumiOptionNames.
func pulumiBlock(kind string) *tfprotov6.SchemaNestedBlock {
	block := &tfprotov6.SchemaBlock{
		Description:     "Pulumi-specific options.",
		DescriptionKind: tfprotov6.StringKindMarkdown,
	}
	for _, name := range parser.PulumiOptionNames(kind) {
		opt, ok := pulumiOptions[name]
		if !ok {
			panic(fmt.Sprintf("no schema for pulumi option %q", name))
		}
		attr := &tfprotov6.SchemaAttribute{
			Name:            name,
			Type:            opt.typ,
			Description:     opt.description,
			DescriptionKind: tfprotov6.StringKindMarkdown,
			Optional:        true,
		}
		if name == "aliases" {
			// Only the object form of an entry completes; the URN string form is
			// valid in Pulumi HCL, but Terraform cannot type a string or object.
			attr.Type = nil
			attr.NestedType = aliasesType()
		}
		block.Attributes = append(block.Attributes, attr)
	}
	return &tfprotov6.SchemaNestedBlock{
		TypeName: "pulumi",
		Block:    block,
		// Terraform rejects MinItems and MaxItems on NestingSingle.
		Nesting: tfprotov6.SchemaNestedBlockNestingModeSingle,
	}
}

// aliasesType is the object form of the entries of `aliases`.
func aliasesType() *tfprotov6.SchemaObject {
	attr := func(name string, typ tftypes.Type, description string) *tfprotov6.SchemaAttribute {
		return &tfprotov6.SchemaAttribute{
			Name: name, Type: typ, Description: description, DescriptionKind: tfprotov6.StringKindMarkdown, Optional: true,
		}
	}
	return &tfprotov6.SchemaObject{
		Nesting: tfprotov6.SchemaObjectNestingModeList,
		Attributes: []*tfprotov6.SchemaAttribute{
			attr("name", tftypes.String, "Previous logical name of the resource."),
			attr("type", tftypes.String, "Previous type token of the resource."),
			attr("stack", tftypes.String, "Previous stack of the resource."),
			attr("project", tftypes.String, "Previous project of the resource."),
			attr("parent_urn", tftypes.String, "URN of the previous parent of the resource."),
			attr("no_parent", tftypes.Bool, "The resource previously had no parent."),
		},
	}
}

// withPulumiBlock adds the `pulumi` options block, unless the package itself
// defines a property of that name.
func withPulumiBlock(schema *tfprotov6.Schema, kind string) *tfprotov6.Schema {
	for _, a := range schema.Block.Attributes {
		if a.Name == "pulumi" {
			return schema
		}
	}
	for _, b := range schema.Block.BlockTypes {
		if b.TypeName == "pulumi" {
			return schema
		}
	}
	schema.Block.BlockTypes = append(schema.Block.BlockTypes, pulumiBlock(kind))
	return schema
}
