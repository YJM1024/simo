// Default modules share a normal mock environment. Fixture-specific modules are always explicit.
export const standardSuites={
  p1:['p1','p1-sync','p1-rail'],
  p2:['p2','p2-ui'],
  p3:['p3'],p4:['p4'],p5:['p5'],
}

export const additionalSuites={
  p1:['p1-persistence','p1-batch','p1-task-states','p1-resilience','p1-navigation','p1-progress','p1-search','p1-content','p1-tasks-ui'],
  p2:['p2-cancel-window','p2-budget','p2-file','p2-list','p2-lifecycle'],
  p3:['p3-more'],p4:['p4-more'],p5:['p5-more','p5-upgrade'],
}

export function knownSuite(domain,name) {
  return [...standardSuites[domain],...additionalSuites[domain]].includes(name)
}
