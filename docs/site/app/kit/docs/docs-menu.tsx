'use client'

import { SidebarTrigger } from 'fumadocs-ui/layouts/notebook/slots/sidebar'
import { Icon } from '../icon'

/** Opens the pages of the docs on a phone. It stands before the brand, in the header of the site. */
export const DocsMenu = ({ label }: { label: string }) => (
  <SidebarTrigger className="k-round k-docs-menu" data-size="small" aria-label={label} title={label}>
    <Icon name="sidebar-simple" />
  </SidebarTrigger>
)
