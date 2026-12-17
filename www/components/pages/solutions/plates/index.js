import { ExpandContract, LockHoldStrip, LockWaitChain, QueryPlanTree } from '@/components/pages/solutions/plates/devtools';
import { HostModeMatrix, PacketPath, ReceiptTape, TwinLiveSplit } from '@/components/pages/solutions/plates/fintech';
import { DualWriteBoard, QueueWaterfall, SequenceDiagram, TwoSidedMarket } from '@/components/pages/solutions/plates/marketplaces';
import { DeployCadence, SubsetNotebook, TwinRings, TwinRun } from '@/components/pages/solutions/plates/saas';

const PLATES = {
  'subset-notebook': SubsetNotebook,
  'deploy-cadence': DeployCadence,
  'twin-rings': TwinRings,
  'twin-run': TwinRun,
  'packet-path': PacketPath,
  'host-mode-matrix': HostModeMatrix,
  'twin-live-split': TwinLiveSplit,
  'receipt-tape': ReceiptTape,
  'sequence-diagram': SequenceDiagram,
  'queue-waterfall': QueueWaterfall,
  'two-sided-market': TwoSidedMarket,
  'dual-write-board': DualWriteBoard,
  'query-plan-tree': QueryPlanTree,
  'lock-wait-chain': LockWaitChain,
  'expand-contract': ExpandContract,
  'lock-hold-strip': LockHoldStrip,
};

export default PLATES;
