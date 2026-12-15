const assert = require('node:assert/strict');
const { chromium } = require('playwright-core');

const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jdhkAAAAASUVORK5CYII=', 'base64');
const image = { name: 'photo.png', mimeType: 'image/png', buffer: png };

async function choose(page, files) {
    const chooser = page.waitForEvent('filechooser');
    await page.getByRole('button', { name: 'Add attachment', exact: true }).tap({ force: true });
    const dialog = await chooser;
    if (files) await dialog.setFiles(files);
    else await dialog.element().dispatchEvent('cancel');
    await page.locator('input[type=file]').waitFor({ state: 'detached' });
}

async function gesture(page, kind) {
    const composer = page.getByRole('group', { name: 'Composer' });
    const box = await composer.boundingBox();
    if (kind === 'paste') {
        // The focused field moves from the mirror to Rune's native IME proxy.
        await page.touchscreen.tap(box.x + box.width / 2, box.y + 22);
        await page.waitForFunction(() => document.activeElement.matches('textarea, input'));
    }
    await page.evaluate(({ kind, box, bytes }) => {
        const data = new DataTransfer();
        const file = new File([new Uint8Array(bytes)], 'photo.png', { type: 'image/png' });
        data.items.add(file);
        data.items.add(file);
        if (kind === 'paste') {
            data.setData('text/plain', 'not part of the draft');
            document.activeElement.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }));
        } else {
            const canvas = document.querySelector('canvas[data-rune-canvas]');
            for (const type of ['dragenter', 'dragover', 'drop']) {
                canvas.dispatchEvent(new DragEvent(type, {
                    dataTransfer: data, bubbles: true, cancelable: true,
                    clientX: box.x + box.width / 2, clientY: box.y + box.height / 2,
                }));
            }
        }
    }, { kind, box, bytes: [...png] });
}

async function uploads(page, origin, prompts, errors) {
    const writes = [], checks = [];
    page.on('request', request => {
        if (request.url().includes('/api/v1/')) {
            (request.method() === 'GET' ? checks : writes).push(request);
        }
    });
    const ready = page.getByRole('group', { name: /photo.png, .*Ready/ });
    const editor = page.getByRole('group', { name: 'Composer' }).getByRole('textbox', { name: 'Message' });
    await editor.tap({ force: true });
    await page.keyboard.insertText('describe my photo');
    await choose(page, image);
    await ready.first().waitFor();
    await choose(page, null);
    await ready.first().waitFor();
    for (const [files, reason] of [
        [{ ...image, buffer: Buffer.alloc(26 << 20) }, /too large/],
        [[image, { ...image, name: 'text.txt', mimeType: 'text/plain' }], /Unsupported file type/],
        [{ ...image, buffer: Buffer.alloc(5 << 20) }, /too large/],
        [{ ...image, buffer: Buffer.alloc(0) }, /Empty file/],
        [Array.from({ length: 10 }, (_, i) => ({ ...image, name: `${i}.png` })), /at most 10/],
    ]) {
        await choose(page, files);
        await page.getByText(reason).first().waitFor();
    }
    assert.deepEqual(writes.map(r => r.method()), ['POST', 'PUT']);
    const [post, put] = writes;
    assert.equal(post.url(), origin + '/api/v1/uploads');
    assert.deepEqual(post.postDataJSON(), { filename: image.name, media_type: image.mimeType, size_bytes: png.length });
    assert.equal(await put.headerValue('content-length'), String(png.length));
    const id = put.url().split('/').pop();
    assert.equal(put.url(), `${post.url()}/${id}`);
    await page.getByRole('button', { name: 'Send', exact: true }).tap({ force: true });
    await page.getByText('received image').first().waitFor();
    assert.equal(prompts.length, 1);
    assert.equal(prompts[0].text, 'describe my photo');
    assert.deepEqual(prompts[0].attachments, [{ blob_id: id }]);
    const { data } = await (await page.request.get(put.url())).json();
    assert.equal(data.state, 'retained');
    assert.equal(data.submission_id, prompts[0].submission_id);
    assert.deepEqual(await (await page.request.get(`${origin}/api/v1/media/${data.media_id}`)).body(), png);
    await ready.first().waitFor({ state: 'detached' });
    assert.deepEqual(errors, []);

    // Retry a lost reservation with the same idempotency key.
    await page.route(post.url(), route => route.abort('failed'), { times: 1 });
    await choose(page, image);
    const retry = page.getByRole('button', { name: 'Retry photo.png' });
    await retry.waitFor();
    await retry.tap({ force: true });
    await ready.first().waitFor();
    assert.deepEqual(writes.slice(2).map(r => r.method()), ['POST', 'POST', 'PUT']);
    const key = writes[2].headers()['idempotency-key'];
    assert(key && key === writes[3].headers()['idempotency-key']);
    await page.getByRole('button', { name: 'Remove photo.png' }).tap({ force: true });
    await ready.first().waitFor({ state: 'detached' });

    // Never repeat an uncertain PUT. Reconcile with GET and require an
    // explicit fresh reservation when the server still reports reserved.
    await page.route(`${post.url()}/*`, route => route.abort('failed'), { times: 1 });
    await choose(page, image);
    const reupload = page.getByRole('button', { name: 'Re-upload photo.png' });
    await reupload.waitFor();
    assert.equal(checks.at(-1).url(), writes.at(-1).url());
    await reupload.tap({ force: true });
    await ready.first().waitFor();
    assert.deepEqual(writes.slice(5).map(r => r.method()), ['POST', 'PUT', 'POST', 'PUT']);
    assert.notEqual(writes[6].url(), writes[8].url());
    assert.deepEqual(errors.filter(e => !e.includes('net::ERR_FAILED')), []);
    errors.length = 0;
    await gesture(page, 'paste');
    await ready.nth(1).waitFor();
    await gesture(page, 'drop');
    await ready.nth(2).waitFor();
    assert.deepEqual(writes.slice(9).map(r => r.method()), ['POST', 'PUT', 'POST', 'PUT']);
    assert.deepEqual(errors, []);
}

async function smoke(origin, shot) {
    const browser = await chromium.launch({
        channel: 'chromium',
        args: ['--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader'],
    });
    try {
        const page = await browser.newPage({
            ignoreHTTPSErrors: true, isMobile: true, hasTouch: true,
            viewport: { width: 390, height: 844 },
        });
        const errors = [], methods = [], prompts = [];
        page.on('pageerror', e => errors.push(e.message));
        page.on('console', msg => { if (msg.type() === 'error') errors.push(msg.text()); });
        page.on('websocket', ws => {
            if (ws.url() !== origin.replace('https:', 'wss:') + '/ws') errors.push(ws.url());
            ws.on('framesent', frame => {
                const { method, params } = JSON.parse(frame.payload);
                methods.push(method);
                if (method === 'run/prompt') prompts.push(params);
            });
        });
        await page.goto(origin + '/?renderer=webgl');
        assert.equal(await page.title(), 'Derby');
        try {
            await page.locator('canvas[data-rune-canvas]').first().waitFor();
            // Rune's accessibility mirror is click-through. Tap the canvas at
            // the controls' bounds without enabling the automation overlay.
            await page.getByRole('button', { name: 'Open sessions' }).tap({ force: true });
            await page.getByRole('listitem').first().tap({ force: true });
            const transcript = page.getByRole('region', { name: 'Transcript' });
            await transcript.getByText('fixture answer').first().waitFor();
            await transcript.getByText('browser question').first().waitFor();
            assert.equal(await transcript.getByText('You', { exact: true }).count(), 1);
            await page.getByText('Connected', { exact: true }).first().waitFor();
            assert(methods.includes('poo/initialize') && methods.includes('session/list'));
            assert(methods.includes('session/load') || methods.includes('session/attach'));
        } finally {
            await page.screenshot({ path: shot });
            console.log({ errors, methods });
            assert.deepEqual(errors, []);
        }
        try {
            await uploads(page, origin, prompts, errors);
        } catch (err) {
            console.log(errors, await page.locator('body').ariaSnapshot());
            throw err;
        }
        errors.length = 0;
        await page.reload();
        await page.getByText(/Cannot verify WebSocket upgrade/).first().waitFor();
        assert.deepEqual(errors.filter(e => !e.includes('WebSocket connection to')), []);
    } finally {
        await browser.close();
    }
}

smoke(...process.argv.slice(2)).catch(error => { console.error(error); process.exitCode = 1; });
