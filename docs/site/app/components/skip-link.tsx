/** First focusable element of every page: moves focus to the content. */
export function SkipLink({ label }: { label: string }) {
  return (
    <a
      className="k-skip"
      href="#main"
      suppressHydrationWarning
      onClick={(event) => {
        const main = document.getElementById('main') ?? document.getElementById('nd-page');
        if (!main) return;
        event.preventDefault();
        main.setAttribute('tabindex', '-1');
        main.focus();
      }}
    >
      {label}
    </a>
  );
}
