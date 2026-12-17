let files = [];
window.takeDerbyShare = () => files.splice(0);

if ('serviceWorker' in navigator) {
    navigator.serviceWorker.register('/share-worker.js').catch(() => {});
    if (location.hash.startsWith('#share=')) {
        const token = location.hash.slice(7);
        history.replaceState(null, '', '/');
        const channel = new MessageChannel();
        files = await new Promise(resolve => {
            const timer = setTimeout(() => resolve([]), 10000);
            channel.port1.onmessage = event => {
                clearTimeout(timer);
                resolve(event.data);
            };
            navigator.serviceWorker.controller?.postMessage(token, [channel.port2]);
        });
        channel.port1.close();
        if (!files.length) {
            throw new Error('Unable to receive shared files. Share up to 10 files of 25 MiB each.');
        }
    }
}
