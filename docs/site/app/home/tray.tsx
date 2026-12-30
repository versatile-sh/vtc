import type { ReactNode } from 'react';
import { Count, playOnce, vars } from '@/kit';

type Lost = { at: number; name: string };

/** Every test that has to run is a dip in the paper, and every test that ran is a bead that drops into its dip. A test that did not run lies beside the tray, and its dip stays empty. With `rows`, the first row is the run that the second one is compared with. */
export function Tray({ beads, across, rows, ran, say, lost, dropped = false }: { beads: ReactNode[]; across: number; rows?: [string, string]; ran: number; say: string; lost?: Lost; dropped?: boolean }) {
  return (
    <div className="k-stage vtc-tray" data-rows={rows ? '' : undefined} style={vars({ '--across': across })}>
      <div>
        {rows?.map((row, at) => (
          <span key={row} className="vtc-row" style={vars({ '--row': at })}>
            {row}
          </span>
        ))}
        <div className="vtc-dips" ref={playOnce} aria-hidden="true">
          {beads.map((bead, at) => (
            <span key={at} className="vtc-dip" data-lost={(dropped && at === lost?.at) || undefined} data-lies={(rows && at < across) || undefined} style={vars({ '--turn': at })}>
              <span className="vtc-bead">
                <span className="k-bead">
                  {bead === null ? null : (
                    <span className="k-bead" data-tone="pigment">
                      {bead}
                    </span>
                  )}
                </span>
              </span>
            </span>
          ))}
        </div>
        <p className="vtc-tally">
          <b>
            <Count>{String(ran)}</Count>
          </b>
          <span>{say}</span>
          {lost ? (
            <code aria-hidden="true" data-on={dropped || undefined}>
              {lost.name}
            </code>
          ) : null}
        </p>
      </div>
    </div>
  );
}
