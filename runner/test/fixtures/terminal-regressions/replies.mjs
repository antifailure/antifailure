// No sockets: even a pending request is just an in-memory promise.
globalThis.fetch = async (_, { signal }) => {
  switch (process.env.REPLY) {
    case 'offline': throw new Error('offline');
    case 'html': return new Response('<html>');
    case 'pending':
      console.error('Waiting for reply');
      return new Promise((_, reject) => {
        const timer = setInterval(() => {}, 1000);
        signal.addEventListener('abort', () => {
          clearInterval(timer);
          reject(new Error('timed out'));
        });
      });
    default: return new Response('', { status: 503 });
  }
};
