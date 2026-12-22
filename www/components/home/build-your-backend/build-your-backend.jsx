import BackendServices from '@/components/home/build-your-backend/services';

const SERVICE_ITEMS = [
  {
    title: 'Database',
    description: "See which migrations lock your tables, and for how long.",
    videoBase: 'postgres-database',
    aspectRatio: 'aspect-588/580',
    width: 588,
    height: 580,
  },
  {
    title: 'Agents',
    description: 'Describe a task. An agent signs in and tries it in a real browser.',
    videoBase: 'authentication',
    aspectRatio: 'aspect-590/440',
    width: 590,
    height: 440,
  },
  {
    title: 'Masking',
    description: 'Personal data is replaced, then the copy is scanned for leaks.',
    videoBase: 'compute',
    aspectRatio: 'aspect-590/300',
    width: 590,
    height: 300,
  },
  {
    title: 'Twins',
    description: 'A temporary copy of your app for every pull request you open.',
    videoBase: 'storage',
    aspectRatio: 'aspect-590/680',
    width: 590,
    height: 680,
  },
  {
    title: 'Network',
    description: 'Block, mock or allow each outside API your app calls.',
    videoBase: 'ai-gateway',
    aspectRatio: 'aspect-592/220',
    width: 592,
    height: 220,
  },
];

const BuildYourBackend = () => <BackendServices items={SERVICE_ITEMS} />;

export default BuildYourBackend;
