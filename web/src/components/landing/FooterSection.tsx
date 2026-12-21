import { Github, Send, ExternalLink } from 'lucide-react'
import { t, Language } from '../../i18n/translations'
import { OFFICIAL_LINKS } from '../../constants/branding'
import { BrandLogo } from '../common/BrandLogo'

interface FooterSectionProps {
  language: Language
}

export default function FooterSection({ language }: FooterSectionProps) {
  const links = {
    social: [
      { name: 'GitHub', href: OFFICIAL_LINKS.github, icon: Github },
      { name: 'Telegram', href: OFFICIAL_LINKS.telegram, icon: Send },
    ],
    resources: [
      {
        name: language === 'zh' ? '文档' : 'Documentation',
        href: 'https://github.com/NoFxAiOS/nofx/blob/main/README.md',
      },
      { name: 'Issues', href: 'https://github.com/NoFxAiOS/nofx/issues' },
      { name: 'Pull Requests', href: 'https://github.com/NoFxAiOS/nofx/pulls' },
    ],
    supporters: [
      { name: 'Gate.io', href: 'https://www.gatenode.xyz/share/VQBGUAxY' },
    ],
  }

  return (
    <footer
      style={{
        background: '#f6f8fc',
        borderTop: '1px solid rgba(25,36,52, 0.14)',
      }}
    >
      <div className="max-w-6xl mx-auto px-4 py-8 md:py-12">
        <div className="grid grid-cols-1 md:grid-cols-4 gap-8 md:gap-10 mb-8 md:mb-12">
          <div className="md:col-span-1">
            <div className="flex items-center gap-3 mb-4">
              <BrandLogo />
            </div>
            <p className="text-sm mb-6" style={{ color: '#707e92' }}>
              {t('futureStandardAI', language)}
            </p>
            <div className="flex items-center gap-3">
              {links.social.map((link) => (
                <a
                  key={link.name}
                  href={link.href}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="w-9 h-9 rounded-lg flex items-center justify-center transition-all hover:scale-110"
                  style={{ background: '#edf1f7', color: '#707e92' }}
                  title={link.name}
                >
                  <link.icon className="w-4 h-4" />
                </a>
              ))}
            </div>
          </div>

          <div>
            <h4
              className="text-sm font-semibold mb-4"
              style={{ color: '#192434' }}
            >
              {t('links', language)}
            </h4>
            <ul className="space-y-3">
              {links.social.map((link) => (
                <li key={link.name}>
                  <a
                    href={link.href}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="text-sm transition-colors hover:text-[#295be8]"
                    style={{ color: '#707e92' }}
                  >
                    {link.name}
                  </a>
                </li>
              ))}
            </ul>
          </div>

          <div>
            <h4
              className="text-sm font-semibold mb-4"
              style={{ color: '#192434' }}
            >
              {t('resources', language)}
            </h4>
            <ul className="space-y-3">
              {links.resources.map((link) => (
                <li key={link.name}>
                  <a
                    href={link.href}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="text-sm transition-colors hover:text-[#295be8] inline-flex items-center gap-1"
                    style={{ color: '#707e92' }}
                  >
                    {link.name}
                    <ExternalLink className="w-3 h-3 opacity-50" />
                  </a>
                </li>
              ))}
            </ul>
          </div>

          <div>
            <h4
              className="text-sm font-semibold mb-4"
              style={{ color: '#192434' }}
            >
              {t('supporters', language)}
            </h4>
            <div className="flex flex-wrap gap-2">
              {links.supporters.map((link) => (
                <a
                  key={link.name}
                  href={link.href}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="text-xs border border-[rgba(25,36,52,0.14)] bg-nofx-bg-lighter rounded-sm px-3 py-1.5 transition-all hover:border-[#295be8] hover:text-[#295be8] hover:bg-[#295be8]/10"
                  style={{ color: '#707e92' }}
                >
                  {link.name}
                </a>
              ))}
            </div>
          </div>
        </div>

        <div
          className="pt-6 text-center text-xs"
          style={{
            color: '#707e92',
            borderTop: '1px solid rgba(25,36,52, 0.14)',
          }}
        >
          <p className="mb-2">{t('footerTitle', language)}</p>
          <p style={{ color: '#a3adbd' }}>{t('footerWarning', language)}</p>
        </div>
      </div>
    </footer>
  )
}
