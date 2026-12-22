import { OFFICIAL_LINKS } from '../../constants/branding'

/** GitHub and Telegram entry points shown in the global header. */
export function CommunityLinks() {
  return (
    <div className="nofx-nav-community">
      <a href={OFFICIAL_LINKS.github} target="_blank" rel="noopener noreferrer">
        GitHub
      </a>
      <a
        href={OFFICIAL_LINKS.telegram}
        target="_blank"
        rel="noopener noreferrer"
      >
        Telegram
      </a>
    </div>
  )
}
