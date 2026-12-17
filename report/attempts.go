package report

import (
	"github.com/qatoolist/cucumber-reporter/cucumber"
	modelmeta "github.com/qatoolist/cucumber-reporter/internal/cucumbermodel"
)

// JoinAttempts adds the results of a separate rerun to the run it repeats. Each scenario in rerun
// becomes the final attempt of the same scenario in first, whose result stays visible as an earlier
// attempt. The rules for a runner's own retries apply: only a strictly passing final attempt rescues
// a failure, and a rescued scenario counts as flaky.
//
// Scenarios match by feature URI, line and name. A rerun scenario that has no match, matches more
// than one scenario, is listed twice, has a different number of Backgrounds or repeats a scenario
// that had already passed returns ErrInvalidInput, as does a rerun Background without a scenario.
// Scenarios that were not rerun stay unchanged, and every scenario keeps its navigation ID. Call it
// again with the result to add another attempt.
//
// Pass features as returned by cucumber.Parse, before rendering or PrepareRun. Neither argument is
// modified.
func JoinAttempts(first, rerun []cucumber.Feature) ([]cucumber.Feature, error) {
	type location struct {
		uri, name string
		line      int
	}
	type group struct{ feature, start, end int } // Backgrounds and the scenario they precede
	// groups lists each scenario together with its Backgrounds. Every result of a whole run must
	// belong to a scenario, because a rerun's other results would not reach the report.
	groups := func(features []modelmeta.Feature, whole bool) (map[location]group, []location, error) {
		found := map[location]group{}
		var order []location
		for fi, f := range features {
			start := 0
			for si, sc := range f.Elements {
				state := modelmeta.ScenarioMetadata(&sc)
				if state.PlainFolded || state.EnhancedFolded {
					return nil, nil, invalidInput("%q:%d was already prepared for rendering; join attempts before that", f.URI, sc.Line)
				}
				if sc.Type == "background" {
					continue
				}
				at := location{normalizedURI(f.URI), sc.Name, sc.Line}
				if _, repeated := found[at]; repeated {
					return nil, nil, invalidInput("%q:%d is listed more than once in one run", f.URI, sc.Line)
				}
				found[at] = group{fi, start, si}
				order = append(order, at)
				start = si + 1
			}
			if whole && start < len(f.Elements) {
				return nil, nil, invalidInput("%q ends with a Background that belongs to no scenario", f.URI)
			}
		}
		return found, order, nil
	}
	out := modelmeta.MergeLegacyRetries(internalFeatures(first))
	again := modelmeta.MergeLegacyRetries(internalFeatures(rerun))
	originals, _, err := groups(out, false)
	if err != nil {
		return nil, publicReportError(err)
	}
	repeats, order, err := groups(again, true)
	if err != nil {
		return nil, publicReportError(err)
	}
	for _, at := range order {
		from := repeats[at]
		to, ok := originals[at]
		if !ok {
			return nil, publicReportError(invalidInput("rerun scenario %q:%d is not in the first run", at.uri, at.line))
		}
		if from.end-from.start != to.end-to.start {
			return nil, publicReportError(invalidInput("rerun scenario %q:%d has a different number of Backgrounds", at.uri, at.line))
		}
		target, source := out[to.feature].Elements[to.start:to.end+1], again[from.feature].Elements[from.start:from.end+1]
		earlier := target[len(target)-1]
		if status, e := attemptStatus(earlier); e != nil || status == modelmeta.StatusPassed {
			return nil, publicReportError(invalidInput("rerun scenario %q:%d had already passed", at.uri, at.line))
		}
		for i, sc := range source {
			state, replaced := modelmeta.ScenarioMetadata(&sc), modelmeta.ScenarioMetadata(&target[i])
			state.NavigationSuffix, state.IdentityNameCount = replaced.NavigationSuffix, replaced.IdentityNameCount
			target[i] = sc
		}
		final := modelmeta.ScenarioMetadata(&target[len(target)-1])
		attempts := modelmeta.ScenarioMetadata(&earlier).PreviousAttempts
		modelmeta.ScenarioMetadata(&earlier).PreviousAttempts = nil
		final.PreviousAttempts = append(append(attempts, earlier), final.PreviousAttempts...)
	}
	return publicFeatures(out), nil
}

// attemptStatus is the raw outcome of one attempt, its Background and hooks included.
func attemptStatus(sc modelmeta.Scenario) (modelmeta.Status, error) {
	folded, err := modelmeta.FoldScenarioSteps(sc, modelmeta.ScenarioMetadata(&sc).AttemptBackground)
	return modelmeta.ExecutionStatus(folded), err
}
