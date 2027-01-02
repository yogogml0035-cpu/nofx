import {
  ArrowRight,
  ArrowUpRight,
  Check,
  MessageSquareText,
  SlidersHorizontal,
  Terminal,
} from 'lucide-react'
import { Link } from 'react-router-dom'
import { useAuth } from '../../contexts/AuthContext'
import { useSystemConfig } from '../../hooks/useSystemConfig'
import { OFFICIAL_LINKS } from '../../constants/branding'
import type { Language } from '../../i18n/translations'
import { ROUTES } from '../../router/paths'
import { BrandLogo } from '../common/BrandLogo'
import { landingCopy } from './landingCopy'

const FEATURES = [
  { icon: MessageSquareText, to: ROUTES.workspace },
  { icon: SlidersHorizontal, to: ROUTES.strategy },
]

const PROTECTED_ROUTES = new Set<string>([
  ROUTES.workspace,
  ROUTES.traders,
  ROUTES.strategy,
  ROUTES.settings,
])

export default function FlowLanding({
  language,
  onLoginRequired,
}: {
  language: Language
  onLoginRequired?: (featureName: string) => void
}) {
  const copy = landingCopy[language]
  const { user } = useAuth()
  const { config: systemConfig } = useSystemConfig()
  // Guests cannot open workspace routes; the landing page shows its login guide instead.
  const guard =
    (to: string, featureName: string) =>
    (event: { preventDefault: () => void }) => {
      if (!user && PROTECTED_ROUTES.has(to)) {
        event.preventDefault()
        onLoginRequired?.(featureName)
      }
    }

  return (
    <div className="nofx-flow-landing">
      <section className="flow-hero">
        <div className="flow-hero-copy">
          <span className="flow-eyebrow">
            <span /> {copy.eyebrow}
          </span>
          <h1>
            {copy.headline}
            <br />
            <em>{copy.headlineEm}</em>
          </h1>
          <p>{copy.lead}</p>
          <div className="flow-hero-actions">
            <Link
              to={ROUTES.workspace}
              className="flow-primary"
              onClick={guard(ROUTES.workspace, copy.openTerminal)}
            >
              {copy.openTerminal} <ArrowRight size={18} />
            </Link>
            <Link to={ROUTES.login}>
              {copy.signIn} <ArrowUpRight size={16} />
            </Link>
            {!user && systemConfig?.initialized === false && (
              <Link to={ROUTES.register}>
                {copy.register} <ArrowUpRight size={16} />
              </Link>
            )}
          </div>
          <div className="flow-hero-trust">
            <span>
              <Check size={14} /> {copy.trustLocal}
            </span>
            <span>
              <Check size={14} /> {copy.trustAccounts}
            </span>
          </div>
        </div>
        <div className="flow-product-preview" aria-label={copy.previewAria}>
          <div className="flow-preview-header">
            <BrandLogo />
            <span>{copy.previewLabel}</span>
            <small>{copy.previewHint}</small>
          </div>
          <div className="flow-preview-content">
            <div className="flow-preview-market">
              <span>{copy.previewKicker}</span>
              <b>{copy.previewTitle}</b>
            </div>
            <svg
              className="flow-preview-chart"
              viewBox="0 0 600 260"
              role="img"
              aria-label={copy.previewAria}
            >
              <defs>
                <linearGradient
                  id="flow-chart-fill"
                  x1="0"
                  y1="0"
                  x2="0"
                  y2="1"
                >
                  <stop stopColor="#295be8" stopOpacity=".13" />
                  <stop offset="1" stopColor="#295be8" stopOpacity="0" />
                </linearGradient>
              </defs>
              {[50, 100, 150, 200].map((y) => (
                <path key={y} d={`M0 ${y}H600`} stroke="#edf1f7" />
              ))}
              {[80, 180, 280, 380, 480].map((x) => (
                <path key={x} d={`M${x} 0V260`} stroke="#edf1f7" />
              ))}
              <path
                d="M0 214 30 200 52 210 80 185 105 190 133 156 154 169 182 128 203 137 229 98 250 119 274 108 300 145 326 129 352 142 378 100 398 115 425 77 449 94 471 59 494 81 520 66V260H0Z"
                fill="url(#flow-chart-fill)"
              />
              <path
                d="m0 214 30-14 22 10 28-25 25 5 28-34 21 13 28-41 21 9 26-39 21 21 24-11 26 37 26-16 26 13 26-42 20 15 27-38 24 17 22-35 23 22 26-15"
                fill="none"
                stroke="#295be8"
                strokeWidth="2.5"
                strokeLinejoin="round"
              />
              <path d="M350 48H600" stroke="#258563" strokeDasharray="4 4" />
              <text x="536" y="39" fill="#258563" fontSize="11">
                {copy.previewHigh}
              </text>
              <path d="M350 135H600" stroke="#295be8" />
              <text x="536" y="126" fill="#295be8" fontSize="11">
                {copy.previewLast}
              </text>
              <path d="M350 180H600" stroke="#ca565e" strokeDasharray="4 4" />
              <text x="536" y="198" fill="#ca565e" fontSize="11">
                {copy.previewLow}
              </text>
            </svg>
            <div className="flow-preview-plans">
              {copy.modules.map((module, index) => (
                <div key={module.title} data-selected={index === 0}>
                  <span>0{index + 1}</span>
                  <strong>{module.title}</strong>
                  <small>{module.body}</small>
                </div>
              ))}
            </div>
            <div className="flow-preview-bottom">
              <span>
                <Check size={14} /> {copy.previewReview}
              </span>
              <span>
                {copy.previewCta} <ArrowUpRight size={14} />
              </span>
            </div>
          </div>
        </div>
      </section>
      <section
        className="flow-exchanges flow-exchanges-local"
        aria-label={copy.exchangesAria}
      >
        <span>{copy.exchangesLabel}</span>
        {copy.exchanges.map((name) => (
          <b key={name}>{name}</b>
        ))}
      </section>
      <section className="flow-features">
        <div className="flow-section-heading">
          <span className="flow-eyebrow">{copy.featuresEyebrow}</span>
          <h2>
            {copy.featuresTitle}
            <br />
            {copy.featuresTitleEm}
          </h2>
          <p>{copy.featuresLead}</p>
        </div>
        {copy.features.map((feature, index) => {
          const Icon = FEATURES[index].icon
          return (
            <article key={feature.title}>
              <Icon size={23} />
              <h3>{feature.title}</h3>
              <p>{feature.body}</p>
              <Link
                to={FEATURES[index].to}
                onClick={guard(FEATURES[index].to, feature.link)}
              >
                {feature.link}
                <ArrowUpRight size={16} />
              </Link>
            </article>
          )
        })}
      </section>
      <section className="flow-local">
        <div>
          <span className="flow-eyebrow">
            <Terminal size={14} /> {copy.localEyebrow}
          </span>
          <h2>
            {copy.localTitle}
            <br />
            {copy.localTitleEm}
          </h2>
          <p>{copy.localBody}</p>
        </div>
        <a
          href={OFFICIAL_LINKS.github}
          target="_blank"
          rel="noopener noreferrer"
        >
          {copy.localCta} <ArrowUpRight size={18} />
        </a>
      </section>
    </div>
  )
}
