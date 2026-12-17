// Keep the incoming Files in memory only until the new window claims them.
const pending = new Map();

self.addEventListener('fetch', event => {
    const request = event.request;
    if (request.method !== 'POST' || request.mode !== 'navigate'
        || request.url !== self.location.origin + '/share') return;

    const token = crypto.randomUUID();
    const ready = request.formData().then(form => {
        const files = form.getAll('files').filter(value => value instanceof File);
        if (!files.length || files.length > 10 || files.some(file => file.size > 25 << 20)) {
            throw new Error('Invalid share');
        }
        const claimed = new Promise(resolve => {
            const timer = setTimeout(resolve, 60000);
            pending.set(token, port => {
                port.postMessage(files);
                clearTimeout(timer);
                resolve();
            });
        }).finally(() => pending.delete(token));
        return { claimed };
    });
    event.waitUntil(ready.then(({ claimed }) => claimed, () => {}));
    event.respondWith(ready.then(
        () => Response.redirect(`${self.location.origin}/#share=${token}`, 303),
        () => new Response('Share up to 10 files of 25 MiB each.', { status: 400 }),
    ));
});

self.addEventListener('message', event => {
    if (event.ports.length && pending.has(event.data)) {
        pending.get(event.data)(event.ports[0]);
        pending.delete(event.data);
    }
});
