# Landing page prototype

A proposal for the antifailure.dev homepage, built as a standalone page so the
design can be judged before anything in `www` changes. Nothing outside this
directory is modified, and it adds no images or video: every asset is imported
from where `www` already keeps it.

```sh
cd prototypes/landing
npm install
npm run dev   # http://localhost:3005
```

## What it tries

- **Hero.** A dot field tells the product's story once and then rests on its
  last frame: a masked golden branches into three twins, and one twin catches
  the 9.5 second lock. Below it, the run view starts tipped back and settles
  flat as the page scrolls.
- **Statement.** A centred sentence fills in word by word as it is read.
- **Capabilities.** Data, network, agents and database sit in one pinned
  section that scrolls sideways, with a tab bar that follows the scroll and
  jumps to a panel when pressed. Below 960 pixels wide or 740 tall the panels
  stack instead.
- **Particles.** One set of particles re-forms into a shape at each section:
  rows for production's data, a prompt for MCP, the command list for the
  quickstart, the comparison as bars, a check for what is proven, and the
  mark. Each move is one eased glide with no spring, and nothing moves once it
  lands. The page opens with the particles forming the mark and handing off
  to the header logo; a click or key skips it.
- **Interactive figures.** The run waterfall, the masking toggle, the seven
  egress modes with a packet route each, the agent transcript and the
  `pg_locks` dot matrix all use the vocabulary and numbers from the README
  and `www`.

Every animation is skipped under `prefers-reduced-motion`. There are no focus
rings, and the copy uses no em dashes, to match the prose rule in
CONTRIBUTING.md.

## What it is not

It is not wired to the CMS in `www`, it has no tests, and it is not part of
`just gate`. If the direction is wanted, the right next step is to port the
sections into `www` on the existing components, one pull request per section.
