| policy, run | the comment says | the check says | merges |
| --- | --- | --- | --- |
| fail, a leaked key beside a passing check | Not ready to merge | A check failed | no |
| fail, a leaked key in a prose change | Not ready to merge | A check failed | no |
| fail, a note a healthy run has | Ready to merge | Every check passed | yes |
| fail, a note that a check did not run | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| fail, a workflow and a passing check: blocked | Could not tell if this is ready to merge | A check failed | no |
| fail, a workflow and a passing check: fail | Not ready to merge | A check failed | no |
| fail, a workflow and a passing check: flaky | Could not tell if this is ready to merge | One workflow comes and goes | no |
| fail, a workflow and a passing check: pass | Ready to merge | Every check passed | yes |
| fail, a workflow and a passing check: unverified | Could not tell if this is ready to merge | A check failed | no |
| fail, blocked beside a pass | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| fail, checks: none could start | Could not tell if this is ready to merge | A check failed | no |
| fail, checks: one could not start | Could not tell if this is ready to merge | A check failed | no |
| fail, checks: one failed | Not ready to merge | A check failed | no |
| fail, checks: one failed and one blocked | Not ready to merge | A check failed | no |
| fail, checks: only a failed one | Not ready to merge | A check failed | no |
| fail, checks: passed | Ready to merge | Every check passed | yes |
| fail, checks: the runner of checks died | Could not tell if this is ready to merge | A check failed | no |
| fail, declared and never ran | Could not tell if this is ready to merge | A check failed | no |
| fail, exploration did not finish | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| fail, flaky beside a pass | Could not tell if this is ready to merge | One workflow comes and goes | no |
| fail, interface has a defect | Not ready to merge | A check failed | no |
| fail, interface has a defect nobody compared | Could not tell if this is ready to merge | A check failed | no |
| fail, interface inspected | Ready to merge | Every check passed | yes |
| fail, invariants alone: broken | Not ready to merge | A check failed | no |
| fail, invariants alone: held | Could not tell if this is ready to merge | A check failed | no |
| fail, invariants alone: not asked | Could not tell if this is ready to merge | A check failed | no |
| fail, invariants and a workflow: broken | Not ready to merge | A check failed | no |
| fail, invariants and a workflow: held | Ready to merge | Every check passed | yes |
| fail, invariants and a workflow: not asked | Could not tell if this is ready to merge | A check failed | no |
| fail, load sent nothing | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| fail, load was cut off | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| fail, masking was not read | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| fail, nothing at all | Could not tell if this is ready to merge | A check failed | no |
| fail, one of two never ran | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| fail, only prose changed | Ready to merge | Every check passed | yes |
| fail, refused | Could not tell if this is ready to merge | Blocked before anything could be checked | no |
| fail, refused, only prose | Could not tell if this is ready to merge | Blocked before anything could be checked | no |
| fail, security: could not look | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| fail, security: found | Not ready to merge | A check failed | no |
| fail, security: only a warning | Could not tell if this is ready to merge | A check failed | no |
| fail, stopped | Could not tell if this is ready to merge | A check failed | no |
| fail, stopped after the checks passed | Could not tell if this is ready to merge | A check failed | no |
| fail, terminal workflows alone: blocked | Could not tell if this is ready to merge | A check failed | no |
| fail, terminal workflows alone: fail | Not ready to merge | A check failed | no |
| fail, terminal workflows alone: flaky | Could not tell if this is ready to merge | One workflow comes and goes | no |
| fail, terminal workflows alone: pass | Ready to merge | Every check passed | yes |
| fail, terminal workflows alone: unverified | Could not tell if this is ready to merge | A check failed | no |
| warn, a leaked key beside a passing check | Not ready to merge | A check failed | no |
| warn, a leaked key in a prose change | Not ready to merge | A check failed | no |
| warn, a note a healthy run has | Ready to merge | Every check passed | yes |
| warn, a note that a check did not run | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| warn, a workflow and a passing check: blocked | Could not tell if this is ready to merge | A check failed | no |
| warn, a workflow and a passing check: fail | Not ready to merge | A check failed | no |
| warn, a workflow and a passing check: flaky | Could not tell if this is ready to merge | One workflow comes and goes | no |
| warn, a workflow and a passing check: pass | Ready to merge | Every check passed | yes |
| warn, a workflow and a passing check: unverified | Could not tell if this is ready to merge | A check failed | no |
| warn, blocked beside a pass | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| warn, checks: none could start | Could not tell if this is ready to merge | A check failed | no |
| warn, checks: one could not start | Could not tell if this is ready to merge | Passed, with something your policy accepts | yes |
| warn, checks: one failed | Ready to merge | Passed, with something your policy accepts | yes |
| warn, checks: one failed and one blocked | Could not tell if this is ready to merge | Passed, with something your policy accepts | yes |
| warn, checks: only a failed one | Ready to merge | Passed, with something your policy accepts | yes |
| warn, checks: passed | Ready to merge | Every check passed | yes |
| warn, checks: the runner of checks died | Could not tell if this is ready to merge | A check failed | no |
| warn, declared and never ran | Could not tell if this is ready to merge | A check failed | no |
| warn, exploration did not finish | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| warn, flaky beside a pass | Could not tell if this is ready to merge | One workflow comes and goes | no |
| warn, interface has a defect | Not ready to merge | A check failed | no |
| warn, interface has a defect nobody compared | Could not tell if this is ready to merge | A check failed | no |
| warn, interface inspected | Ready to merge | Every check passed | yes |
| warn, invariants alone: broken | Not ready to merge | A check failed | no |
| warn, invariants alone: held | Could not tell if this is ready to merge | A check failed | no |
| warn, invariants alone: not asked | Could not tell if this is ready to merge | A check failed | no |
| warn, invariants and a workflow: broken | Not ready to merge | A check failed | no |
| warn, invariants and a workflow: held | Ready to merge | Every check passed | yes |
| warn, invariants and a workflow: not asked | Could not tell if this is ready to merge | Passed, with something your policy accepts | yes |
| warn, load sent nothing | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| warn, load was cut off | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| warn, masking was not read | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| warn, nothing at all | Could not tell if this is ready to merge | A check failed | no |
| warn, one of two never ran | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| warn, only prose changed | Ready to merge | Every check passed | yes |
| warn, refused | Could not tell if this is ready to merge | Blocked before anything could be checked | no |
| warn, refused, only prose | Could not tell if this is ready to merge | Blocked before anything could be checked | no |
| warn, security: could not look | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| warn, security: found | Not ready to merge | A check failed | no |
| warn, security: only a warning | Could not tell if this is ready to merge | A check failed | no |
| warn, stopped | Could not tell if this is ready to merge | A check failed | no |
| warn, stopped after the checks passed | Could not tell if this is ready to merge | A check failed | no |
| warn, terminal workflows alone: blocked | Could not tell if this is ready to merge | A check failed | no |
| warn, terminal workflows alone: fail | Not ready to merge | A check failed | no |
| warn, terminal workflows alone: flaky | Could not tell if this is ready to merge | One workflow comes and goes | no |
| warn, terminal workflows alone: pass | Ready to merge | Every check passed | yes |
| warn, terminal workflows alone: unverified | Could not tell if this is ready to merge | A check failed | no |
| ignore, a leaked key beside a passing check | Not ready to merge | A check failed | no |
| ignore, a leaked key in a prose change | Not ready to merge | A check failed | no |
| ignore, a note a healthy run has | Ready to merge | Every check passed | yes |
| ignore, a note that a check did not run | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| ignore, a workflow and a passing check: blocked | Could not tell if this is ready to merge | A check failed | no |
| ignore, a workflow and a passing check: fail | Not ready to merge | A check failed | no |
| ignore, a workflow and a passing check: flaky | Could not tell if this is ready to merge | One workflow comes and goes | no |
| ignore, a workflow and a passing check: pass | Ready to merge | Every check passed | yes |
| ignore, a workflow and a passing check: unverified | Could not tell if this is ready to merge | A check failed | no |
| ignore, blocked beside a pass | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| ignore, checks: none could start | Could not tell if this is ready to merge | A check failed | no |
| ignore, checks: one could not start | Could not tell if this is ready to merge | Passed, with something your policy accepts | yes |
| ignore, checks: one failed | Ready to merge | Passed, with something your policy accepts | yes |
| ignore, checks: one failed and one blocked | Could not tell if this is ready to merge | Passed, with something your policy accepts | yes |
| ignore, checks: only a failed one | Ready to merge | Passed, with something your policy accepts | yes |
| ignore, checks: passed | Ready to merge | Every check passed | yes |
| ignore, checks: the runner of checks died | Could not tell if this is ready to merge | A check failed | no |
| ignore, declared and never ran | Could not tell if this is ready to merge | A check failed | no |
| ignore, exploration did not finish | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| ignore, flaky beside a pass | Could not tell if this is ready to merge | One workflow comes and goes | no |
| ignore, interface has a defect | Not ready to merge | A check failed | no |
| ignore, interface has a defect nobody compared | Could not tell if this is ready to merge | A check failed | no |
| ignore, interface inspected | Ready to merge | Every check passed | yes |
| ignore, invariants alone: broken | Not ready to merge | A check failed | no |
| ignore, invariants alone: held | Could not tell if this is ready to merge | A check failed | no |
| ignore, invariants alone: not asked | Could not tell if this is ready to merge | A check failed | no |
| ignore, invariants and a workflow: broken | Not ready to merge | A check failed | no |
| ignore, invariants and a workflow: held | Ready to merge | Every check passed | yes |
| ignore, invariants and a workflow: not asked | Could not tell if this is ready to merge | Passed, with something your policy accepts | yes |
| ignore, load sent nothing | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| ignore, load was cut off | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| ignore, masking was not read | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| ignore, nothing at all | Could not tell if this is ready to merge | A check failed | no |
| ignore, one of two never ran | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| ignore, only prose changed | Ready to merge | Every check passed | yes |
| ignore, refused | Could not tell if this is ready to merge | Blocked before anything could be checked | no |
| ignore, refused, only prose | Could not tell if this is ready to merge | Blocked before anything could be checked | no |
| ignore, security: could not look | Could not tell if this is ready to merge | Nothing failed, but some checks have no answer | no |
| ignore, security: found | Not ready to merge | A check failed | no |
| ignore, security: only a warning | Could not tell if this is ready to merge | A check failed | no |
| ignore, stopped | Could not tell if this is ready to merge | A check failed | no |
| ignore, stopped after the checks passed | Could not tell if this is ready to merge | A check failed | no |
| ignore, terminal workflows alone: blocked | Could not tell if this is ready to merge | A check failed | no |
| ignore, terminal workflows alone: fail | Not ready to merge | A check failed | no |
| ignore, terminal workflows alone: flaky | Could not tell if this is ready to merge | One workflow comes and goes | no |
| ignore, terminal workflows alone: pass | Ready to merge | Every check passed | yes |
| ignore, terminal workflows alone: unverified | Could not tell if this is ready to merge | A check failed | no |
