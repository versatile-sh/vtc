import { useLocation } from 'react-router';
import { langOf, type Lang } from './i18n';

/** The language of the address being read, also on a page that no route matched. */
export function useLang(): Lang {
  return langOf(useLocation().pathname.split('/')[1]);
}
