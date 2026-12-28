package main

import (
	"context"
	"encoding/json"
	"maps"
	"path/filepath"

	"github.com/opencharly/charly/charly/internal/ir"
	"github.com/opencharly/charly/charly/internal/repository"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// labelsOf are the labels of a box's artifact (D-CANDY-8).
func (p *loadedProject) labelsOf(ctx context.Context, box *linkedNode, stack ir.Stack) (spec.Labels, error) {
	out, err := ir.Label(stack)
	if err != nil {
		return out, err
	}
	out.Box, out.Os = p.refs[box], p.refs[p.systemOf(box)]
	if out.Rev, err = box.Project.rev(ctx); err != nil {
		return out, err
	}
	out.Tag = box.Project.Tag
	for _, n := range p.skillsOf(box) {
		body, err := n.body()
		if err != nil {
			return out, err
		}
		value := maps.Clone(body.Value)
		value["name"] = n.Name
		data, err := json.Marshal(value)
		if err != nil {
			return out, err
		}
		var skill spec.LabelSkillSpec
		if err := json.Unmarshal(data, &skill); err != nil {
			return out, err
		}
		out.Skill = append(out.Skill, skill)
	}
	return out, nil
}

// rev is the commit a project is read at, if it has one: a checkout with changes has none, and neither has a working
// tree an override names (D-REF-9).
func (p *project) rev(ctx context.Context) (spec.Rev, error) {
	if at := atRev.FindString(p.Key); at != "" {
		return spec.Rev(at[1:]), nil
	}
	if !filepath.IsAbs(p.Key) {
		return "", nil
	}
	rev, err := repository.RevOf(ctx, p.Dir)
	if err != nil {
		return "", callerror.Errorf("unavailable", "%s", err)
	}
	return spec.Rev(rev), nil
}
