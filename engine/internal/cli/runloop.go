package cli

import (
	"iter"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Each yield runs one phase synchronously. Once it returns the next decision
// sees that phase's observations, including partial results on failure.
type runPhase int

const (
	inspectFiles runPhase = iota
	prepareCopy
	hostChecks
	prepareObservations
	verifyInitialData
	readInitialPages
	exploreGoals
	probeAccess
	driveWorkflows
	discardCachedChecks
	runCommands
	collectQueries
	joinMeasurements
	inspectDatabase
	measureLoad
	compareCopies
	injectFaults
	compareTraffic
	collectEvidence
	finishRun
)

// Values supplied by the executor are read only after the producing phase.
type phaseLoop struct {
	work                    phaseWork
	concurrentLoad          bool
	faults, interfaceFailed bool
	skipTraffic             string
}

func (t runTree) phases(out *checked, loop *phaseLoop, throwaway bool) iter.Seq[runPhase] {
	return func(yield func(runPhase) bool) {
		if len(t.plan.Only) == 0 && !yield(inspectFiles) {
			return
		}
		db := t.manifest.Database
		if !t.setup(db != nil && db.Provider == schema.DBPgURL) {
			if yield(hostChecks) {
				yield(finishRun)
			}
			return
		}
		if !yield(prepareCopy) {
			return
		}
		if out.UpErr != nil || out.failedMigration {
			yield(finishRun)
			return
		}

		loop.work = t.work(throwaway)
		work := loop.work
		if !yield(prepareObservations) || work.mask && !yield(verifyInitialData) || !yield(readInitialPages) {
			return
		}
		if work.explore && !yield(exploreGoals) || work.access && !yield(probeAccess) {
			return
		}
		if !yield(driveWorkflows) {
			return
		}
		next := t.afterTasks(out.Test, out.TestErr != nil)
		if next.fresh && !yield(discardCachedChecks) {
			return
		}
		if !yield(runCommands) {
			return
		}
		next = t.afterChecks(next, out.Checks, out.ChecksErr != nil)
		if next.queries && !yield(collectQueries) {
			return
		}
		if !yield(joinMeasurements) {
			return
		}
		if work.migrate && !yield(inspectDatabase) {
			return
		}
		if work.load && !loop.concurrentLoad && !yield(measureLoad) {
			return
		}
		if work.compare && !yield(compareCopies) {
			return
		}
		if work.faults && !yield(injectFaults) {
			return
		}
		loop.skipTraffic = t.trafficReason(next, loop.faults, loop.interfaceFailed)
		if t.plan.AutomaticLoad && !yield(compareTraffic) {
			return
		}
		if yield(collectEvidence) {
			yield(finishRun)
		}
	}
}
