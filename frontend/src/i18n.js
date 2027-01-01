// Public entry point for all applications. The sign-in form uses the same
// preferences and label observer with only its own small dictionary.
import {english, formatEnglish} from './i18n-en.js'
import {installEnglish} from './console-preferences.js'

installEnglish(english, formatEnglish)
export {
  installI18n,
  t,
  setTheme,
  setLanguage,
  openLanguage,
  storedThemes,
  refreshBrand,
} from './console-preferences.js'
