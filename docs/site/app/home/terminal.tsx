const toneOf = (line: string) => (/^(DIFF|FAIL|problem)/.test(line) ? 'bad' : /^(SAME|PASS)/.test(line) ? 'good' : undefined);

/** Output of a command as vtc prints it; the colour only repeats the first word of a line. */
export function Terminal({ command, lines, exit }: { command: string; lines: string[]; exit?: number }) {
  return (
    <pre className="vtc-terminal" tabIndex={0}>
      <code>
        <span data-tone="quiet">$ {command}</span>
        {lines.map((line) => (
          <span key={line} data-tone={toneOf(line)}>
            {line}
          </span>
        ))}
        {exit === undefined ? null : <span data-tone="quiet">exit {exit}</span>}
      </code>
    </pre>
  );
}
