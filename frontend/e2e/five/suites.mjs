// Default modules share a normal mock environment. Fixture-specific modules are always explicit.
export const standardSuites={
  p1:['p1','p1-sync','p1-rail'],
  p2:['p2','p2-ui'],
  p3:['p3'],p4:['p4'],p5:['p5'],
  p6:['p6'],p7:['p7'],p8:['p8'],p9:['p9'],p10:['p10'],
}

export const additionalSuites={
  p1:['p1-persistence','p1-batch','p1-task-states','p1-resilience','p1-navigation','p1-counts','p1-ancestor','p1-overview','p1-progress','p1-search','p1-content','p1-tasks-ui','p1-stop','p1-wire','p1-queues','p1-contract-tail','p1-task-boundaries','p1-domain-environment'],
  p2:['p2-cancel-window','p2-budget','p2-token-budget','p2-file','p2-list','p2-lifecycle','p2-states','p2-recovery'],
  p3:['p3-more','p3-m20'],p4:['p4-more','p4-paths','p4-invalid-generation'],p5:['p5-more','p5-upgrade','p5-accessibility'],p8:['p8-boundaries','p8-entry','p8-ops','p8-backup-input','p8-about'],p9:['p9-boundaries'],p10:['p10-domain'],
}

export function knownSuite(domain,name) {
  return [...(standardSuites[domain] ?? []),...(additionalSuites[domain] ?? [])].includes(name)
}

export const allSuites = [
  ...standardSuites.p1, 'p1-persistence', 'p1-persistence-restart', ...additionalSuites.p1.slice(1), 'p1-wire-restart',
  ...standardSuites.p2, ...additionalSuites.p2, 'p2-recovery-restart',
  ...standardSuites.p3, ...additionalSuites.p3,
  ...standardSuites.p4, ...additionalSuites.p4,
  'p5-r1', 'p5-r2', 'p5-ranking', 'p5-upgrade', 'p5-upgrade-restart', 'p5-accessibility',
  ...standardSuites.p6, ...standardSuites.p7, ...standardSuites.p8, ...additionalSuites.p8,
  ...standardSuites.p9, ...additionalSuites.p9, ...standardSuites.p10, ...additionalSuites.p10,
]
