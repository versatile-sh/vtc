import { site } from '../app/lib/site';
import type { Guide } from './find';

/** What llms.txt says of vtc before its pages. Each line is a fact of the README. */
export const guide: Omit<Guide, 'sections'> = {
  id: site.id,
  repo: site.repo,
  good: [
    'A Go test step that is the slowest part of a check: it is cut into parts of about the same recorded time, on one machine or across a CI matrix.',
    'A Playwright, Jest or Cypress suite, or any runner that writes JUnit (pytest, RSpec, Gradle, Maven, .NET, cargo nextest), split over several machines.',
    'A check after the run that every test ran in exactly one part, and a comparison of the fast run with the serial one, test by test.',
    'A run of only the tests that a change reaches, once that selection has agreed with full runs often enough.',
  ],
  not: [
    'Building, linting or caching the tasks of a whole repository. That is the work of a task runner, such as shinsoku.',
    'Writing or running tests by itself: a step is a shell command, and the test runner of the project does the work.',
    'A promise of speed for every project: vtc is new, and no large project has run it in parallel yet.',
  ],
  install: [`\`${site.install}\`, with Go 1.27.3 or later. The release v1.0.0 has an earlier name of the tool and lacks what these pages show.`],
};
