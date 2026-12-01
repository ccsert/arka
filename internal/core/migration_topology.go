package core

import (
	"context"
	"fmt"
	"slices"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type migrationTopologyStep struct {
	remote         spi.RemoteRepository
	selected       bool
	visiting, done bool
	depth, edges   int
	issue          string
}

func migrationProvisionOrder(repositories []spi.RemoteRepository, filter map[string]struct{}, preserve bool) []*migrationTopologyStep {
	steps := make([]*migrationTopologyStep, 0, len(repositories))
	selected := func(name string) bool {
		_, ok := filter[name]
		return len(filter) == 0 || ok
	}
	if !preserve {
		for _, remote := range repositories {
			if selected(remote.Name) {
				steps = append(steps, &migrationTopologyStep{remote: remote, selected: true})
			}
		}
		return steps
	}

	byName := make(map[string]*migrationTopologyStep, len(repositories))
	for _, remote := range repositories {
		if step, exists := byName[remote.Name]; exists {
			step.issue = fmt.Sprintf("source repository %q is duplicated in the inventory", remote.Name)
			continue
		}
		byName[remote.Name] = &migrationTopologyStep{remote: remote, selected: selected(remote.Name)}
	}

	var visit func(*migrationTopologyStep)
	visit = func(step *migrationTopologyStep) {
		if step.done {
			return
		}
		if step.visiting {
			step.issue = fmt.Sprintf("group membership cycle at %q", step.remote.Name)
			return
		}
		step.visiting = true
		if step.issue == "" && domain.RepoType(step.remote.Type) == domain.RepoTypeGroup {
			step.issue = inspectMigrationGroup(step, byName, visit)
		}
		step.visiting, step.done = false, true
		steps = append(steps, step)
	}

	// Put selected hosted and proxy repositories first. Visit groups in
	// postorder so every nested dependency is available before its parent.
	for _, remote := range repositories {
		if selected(remote.Name) && domain.RepoType(remote.Type) != domain.RepoTypeGroup {
			visit(byName[remote.Name])
		}
	}
	for _, remote := range repositories {
		if selected(remote.Name) {
			visit(byName[remote.Name])
		}
	}
	return steps
}

func inspectMigrationGroup(step *migrationTopologyStep, byName map[string]*migrationTopologyStep, visit func(*migrationTopologyStep)) string {
	remote := step.remote
	if remote.MemberNames == nil {
		return "source group settings do not include member names"
	}
	seen := make(map[string]struct{}, len(remote.MemberNames))
	step.depth = 1
	step.edges = len(remote.MemberNames)
	if step.edges > domain.MaxGroupEdges {
		return fmt.Sprintf("group edge budget exceeded at %q", remote.Name)
	}
	for _, name := range remote.MemberNames {
		if _, duplicate := seen[name]; duplicate {
			return fmt.Sprintf("duplicate group member %q", name)
		}
		seen[name] = struct{}{}
		member, ok := byName[name]
		if !ok {
			return fmt.Sprintf("group member %q is missing from the source inventory", name)
		}
		if member.remote.Format != remote.Format {
			return fmt.Sprintf("group member %q format %q does not match group format %q", name, member.remote.Format, remote.Format)
		}
		visit(member)
		if member.issue != "" {
			return member.issue
		}
		step.depth = max(step.depth, 1+member.depth)
		step.edges += member.edges
		if step.depth > domain.MaxGroupDepth {
			return fmt.Sprintf("group depth exceeds %d at %q", domain.MaxGroupDepth, remote.Name)
		}
		if step.edges > domain.MaxGroupEdges {
			return fmt.Sprintf("group edge budget exceeded at %q", remote.Name)
		}
	}
	return ""
}

func migrationGroupMembers(names []string, results map[string]ProvisionedRepository) ([]domain.RepoID, string) {
	members := make([]domain.RepoID, 0, len(names))
	for _, name := range names {
		member := results[name]
		switch member.Outcome {
		case "created", "planned", "skipped_existing":
			members = append(members, member.RepoID)
		default:
			return nil, fmt.Sprintf("group member %q is unavailable: %s", name, member.Reason)
		}
	}
	return members, ""
}

// Re-read persisted descendants against the source plan, even if an
// intermediate group was already accepted earlier in this provisioning pass.
func (k *Kernel) verifyMigrationGroupDependencies(ctx context.Context, names []string, results map[string]ProvisionedRepository) error {
	seen := make(map[string]bool)
	var check func(string) error
	check = func(name string) error {
		child := results[name]
		if seen[name] || child.RepoType != domain.RepoTypeGroup {
			return nil
		}
		seen[name] = true
		if child.Outcome != "planned" {
			expected, issue := migrationGroupMembers(child.memberNames, results)
			if issue != "" {
				return domain.InvalidInput(issue)
			}
			actual, err := k.store.GetRepository(ctx, child.RepoID)
			if domain.IsCode(err, domain.ErrCodeNotFound) || err == nil &&
				(actual.Format != child.Format || actual.Type != child.RepoType || !slices.Equal(actual.MemberIDs, expected)) {
				return domain.Conflict(fmt.Sprintf("group member %q membership or member order differs from the source after provisioning", name))
			}
			if err != nil {
				return err
			}
		}
		for _, member := range child.memberNames {
			if err := check(member); err != nil {
				return err
			}
		}
		return nil
	}
	for _, name := range names {
		if err := check(name); err != nil {
			return err
		}
	}
	return nil
}

func (k *Kernel) recordProvisionExisting(ctx context.Context, item *ProvisionedRepository, existing domain.Repository, preserve bool,
	members []domain.RepoID, results map[string]ProvisionedRepository) {
	if preserve && (existing.Format != item.Format || existing.Type != item.RepoType) {
		item.Outcome, item.Reason = "failed", "existing repository has a different format or type"
		return
	}
	if preserve && existing.Type == domain.RepoTypeGroup {
		if err := k.confirmExistingMigrationGroup(ctx, existing, members, item.memberNames, results); err != nil {
			item.Outcome, item.Reason = "failed", err.Error()
			return
		}
	}
	item.Outcome = "skipped_existing"
	item.RepoID = existing.ID
	item.RepoType = existing.Type
	item.Reason = "repository already exists"
}

func (k *Kernel) confirmExistingMigrationGroup(ctx context.Context, existing domain.Repository, members []domain.RepoID,
	names []string, results map[string]ProvisionedRepository) error {
	checkParent := func(ctx context.Context) error {
		current, err := k.store.GetRepository(ctx, existing.ID)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return domain.Conflict(fmt.Sprintf("existing group %q disappeared during provisioning", existing.Name))
		}
		if err != nil {
			return err
		}
		if current.Name != existing.Name || current.Format != existing.Format || current.Type != existing.Type ||
			!slices.Equal(current.MemberIDs, members) {
			return domain.Conflict(fmt.Sprintf("existing group %q membership or member order differs from the source", existing.Name))
		}
		return nil
	}
	checkTopology := func(readCtx context.Context) error {
		if err := k.verifyMigrationGroupDependencies(readCtx, names, results); err != nil {
			return err
		}
		return checkParent(readCtx)
	}
	if err := k.withReadSnapshot(ctx, checkTopology); err != nil {
		return err
	}
	// A topology write may commit during the first snapshot. Confirm the
	// parent and its descendants together again before reporting reuse.
	return k.withReadSnapshot(ctx, checkTopology)
}
