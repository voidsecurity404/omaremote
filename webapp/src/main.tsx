import { render } from 'preact'
import { App } from './app'
import { setup, tg } from './telegram'
import './styles.css'

setup()

function applyTheme() {
  const root = document.documentElement
  root.dataset.scheme = tg?.colorScheme ?? (matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark')
  try {
    const bg = getComputedStyle(root).getPropertyValue('--bg').trim()
    if (bg && tg?.setHeaderColor && tg.isVersionAtLeast('6.1')) tg.setHeaderColor('secondary_bg_color')
    if (tg?.setBackgroundColor && tg.isVersionAtLeast('6.1')) tg.setBackgroundColor('secondary_bg_color')
    if (tg?.setBottomBarColor && tg.isVersionAtLeast('7.10')) tg.setBottomBarColor('secondary_bg_color')
  } catch { /* old client */ }
}
applyTheme()
tg?.onEvent?.('themeChanged', applyTheme)

render(<App />, document.getElementById('app')!)
