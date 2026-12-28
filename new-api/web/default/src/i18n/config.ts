/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import i18n, { type BackendModule } from 'i18next'
import LanguageDetector from 'i18next-browser-languagedetector'
import { initReactI18next } from 'react-i18next'

import { panelStorageKey } from '@/lib/panel-path'

import en from './locales/en.json'
import zh from './locales/zh.json'

export const resources = {
  en,
  zh,
} as const

// Keep the common languages immediately available. Other dictionaries should
// not delay every Chinese/English page visit, but still load on detection or
// changeLanguage through i18next's normal completion/fallback lifecycle.
const languageLoaders = {
  fr: () => import('./locales/fr.json'),
  ru: () => import('./locales/ru.json'),
  ja: () => import('./locales/ja.json'),
  vi: () => import('./locales/vi.json'),
}
const languageBackend: BackendModule = {
  type: 'backend',
  init() {},
  read(language, namespace, callback) {
    const loader = languageLoaders[language as keyof typeof languageLoaders]
    if (!loader || namespace !== 'translation') {
      callback(null, {})
      return
    }
    loader().then(
      (module) => callback(null, module.default.translation),
      (error: unknown) =>
        callback(
          error instanceof Error
            ? error
            : new Error('Language resource could not be loaded'),
          false
        )
    )
  },
}

i18n
  .use(languageBackend)
  .use(LanguageDetector)
  .use(initReactI18next)
  .init({
    resources,
    partialBundledLanguages: true,
    fallbackLng: 'en',
    supportedLngs: ['en', 'zh', 'fr', 'ru', 'ja', 'vi'],
    load: 'languageOnly', // Convert zh-CN -> zh
    nsSeparator: false, // Allow literal colons in keys (e.g., URLs, labels)
    debug: (import.meta as ImportMeta & {env?: {DEV?: boolean}}).env?.DEV ?? false,
    interpolation: {
      escapeValue: false, // not needed for react as it escapes by default
    },
    detection: {
      lookupLocalStorage: panelStorageKey('i18nextLng'),
      order: ['localStorage', 'navigator'],
      caches: ['localStorage'],
    },
  })

export default i18n
