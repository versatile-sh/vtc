'use client'

import { useEffect, useState } from 'react'
import { createMenuController, Menu, MenuContent, MenuItem } from '@ui-sdk/react/menu'
import { Icon } from './icon'
import type { Action, Asked } from './popups'

/** The list of a `Menu`. It is a file of its own, so that a page fetches it only when somebody reaches for it. */
export default function MenuList({
  asked,
  open,
  onClose,
  actions,
  onAction,
  align,
}: {
  asked: Asked
  open: boolean
  onClose: () => void
  actions: Action[]
  onAction: ((value: string) => void) | undefined
  align: 'start' | 'center' | 'end'
}) {
  const [menu] = useState(() => createMenuController())
  useEffect(
    function openWithFocus() {
      void (open ? menu.open(asked) : menu.close())
    },
    [menu, open, asked],
  )
  return (
    <Menu
      controller={menu}
      onOpenChange={(next) => !next && onClose()}
      {...(onAction ? { onAction: (value: string) => onAction(value) } : {})}
    >
      <MenuContent
        className="k-popup"
        side="bottom"
        align={align}
        sideOffset={8}
        collisionPadding={16}
        finalFocus={asked.anchor}
      >
        {actions.map(({ value, label, note, icon, render, chosen }) => (
          <MenuItem
            key={value}
            className="k-popup-item"
            value={value}
            data-chosen={chosen || undefined}
            {...(render ? { render } : {})}
          >
            {icon && <Icon name={icon} />}
            <span>
              {label}
              {note && <small>{note}</small>}
            </span>
            {chosen && <Icon name="check" />}
          </MenuItem>
        ))}
      </MenuContent>
    </Menu>
  )
}
