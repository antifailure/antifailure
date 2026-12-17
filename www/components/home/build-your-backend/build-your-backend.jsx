import BackendServices from '@/components/home/build-your-backend/services';

const SERVICE_ITEMS = [
  {
    title: 'Database',
    description: "Migrations rehearsed at production's row counts, locks sampled.",
    videoBase: 'postgres-database',
    aspectRatio: 'aspect-588/580',
    width: 588,
    height: 580,
  },
  {
    title: 'Agents',
    description: 'Workflows written as sentences, run by agents that sign in like people.',
    videoBase: 'authentication',
    aspectRatio: 'aspect-590/440',
    width: 590,
    height: 440,
  },
  {
    title: 'Masking',
    description: 'Rules run in resumable chunks, and a scanner proves the result.',
    videoBase: 'compute',
    aspectRatio: 'aspect-590/300',
    width: 590,
    height: 300,
  },
  {
    title: 'Twins',
    description: 'A disposable copy of production for every pull request you open.',
    videoBase: 'storage',
    aspectRatio: 'aspect-590/680',
    width: 590,
    height: 680,
  },
  {
    title: 'Egress',
    description: 'Model and vendor APIs blocked, mocked or emulated per host.',
    videoBase: 'ai-gateway',
    aspectRatio: 'aspect-592/220',
    width: 592,
    height: 220,
  },
];

const BuildYourBackend = () => <BackendServices items={SERVICE_ITEMS} />;

export default BuildYourBackend;
