import { lazy, Suspense, useState, type ComponentProps } from 'react';

const Dialog = lazy(() => import('@/kit/docs/search'));

/** Downloads the search engine the first time the dialog opens, not with the page. */
export default function SearchGate(props: ComponentProps<typeof Dialog>) {
  const [armed, setArmed] = useState(props.open);
  if (props.open && !armed) setArmed(true);
  return armed ? (
    <Suspense fallback={null}>
      <Dialog {...props} />
    </Suspense>
  ) : null;
}
