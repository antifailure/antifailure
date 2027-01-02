import type { Decisions, Result } from './decision.ts';

export const cart: Result = { screen: 'Cart', quantity: 0, attempts: 0, orders: [] };

export const checkout: Decisions = last => {
  const { screen, attempts, quantity } = last;
  if (screen === 'Cart') {
    return [1, 2, 3].map(quantity => ({
      choice: { action: 'Buy ' + quantity },
      expected: { ...last, quantity, screen: 'Pay for ' + quantity },
    }));
  }
  const confirmed = { quantity, attempts, orders: [quantity], screen: 'Order confirmed' };
  if (screen.startsWith('Waiting')) {
    return [{ choice: { action: 'Check status' }, expected: confirmed }];
  }
  const first = screen.startsWith('Pay for');
  if (!first && !screen.startsWith('Bank unavailable') && !screen.startsWith('Service busy')) return [];
  const cancel = { choice: { action: 'Cancel' }, expected: { ...last, screen: 'Cancelled' } };
  if (attempts >= 7) return [cancel];
  const options = ['Approved', 'Bank unavailable', 'Service busy', 'Late reply'].map(reply => ({
    choice: { action: first ? 'Place order' : 'Retry', reply },
    expected: {
      ...(reply === 'Approved' ? confirmed : {
        quantity,
        screen: (reply === 'Late reply' ? 'Waiting' : reply) + ' for ' + quantity,
        orders: [],
      }),
      attempts: attempts + 1,
    },
  }));
  return first ? options : [cancel, ...options];
};
