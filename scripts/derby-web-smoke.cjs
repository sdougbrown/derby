const assert = require('node:assert/strict');
const { chromium } = require('playwright-core');

const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jdhkAAAAASUVORK5CYII=', 'base64');
const image = { name: 'photo.png', mimeType: 'image/png', buffer: png };

async function choose(page, files) {
    let dialog;
    for (let attempt = 0; attempt < 4 && !dialog; attempt++) {
        const chooser = page.waitForEvent('filechooser', { timeout: 2500 });
        await tap(button(page, 'Add attachment'));
        try {
            dialog = await chooser;
        } catch (error) {
            if (attempt === 3) throw error;
            await new Promise(resolve => setTimeout(resolve, 150));
        }
    }
    if (files) await dialog.setFiles(files);
    else await dialog.element().dispatchEvent('cancel');
    await page.locator('input[type=file]').waitFor({ state: 'detached' });
}

async function gesture(page, kind, documentFile = false) {
    const composer = page.getByRole('group', { name: 'Composer' });
    const box = await composer.boundingBox();
    if (kind === 'paste') {
        // The focused field moves from the mirror to Rune's native IME proxy.
        if (!await page.evaluate(() => document.activeElement.matches('textarea, input'))) {
            await tap(editor(page));
        }
        await page.waitForFunction(() => document.activeElement.matches('textarea, input'));
    }
    await page.evaluate(({ kind, box, bytes, documentFile }) => {
        const data = new DataTransfer();
        const file = documentFile ? new File(['notes'], 'notes.txt')
            : new File([new Uint8Array(bytes)], 'photo.png', { type: 'image/png' });
        data.items.add(file);
        if (!documentFile) data.items.add(file);
        if (kind === 'paste') {
            data.setData('text/plain', documentFile ? 'fallback text' : 'not part of the draft');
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
    }, { kind, box, bytes: [...png], documentFile });
}

async function rejectedChoices(page, ready) {
    await choose(page, null);
    await ready.first().waitFor();
    for (const [files, reason] of [
        [{ ...image, buffer: Buffer.alloc(26 << 20) }, /too large/],
        [{ name: 'big.bin', mimeType: 'application/octet-stream', buffer: Buffer.alloc(26 << 20) }, /too large/],
        [{ ...image, buffer: Buffer.alloc(5 << 20) }, /too large/],
        [{ ...image, buffer: Buffer.alloc(0) }, /Empty file/],
        [Array.from({ length: 10 }, (_, i) => ({ ...image, name: `${i}.png` })), /at most 10/],
    ]) {
        await choose(page, files);
        await page.getByText(reason).first().waitFor();
    }
}

async function uploads(page, origin, frames, errors, mode) {
    const start = frames.length;
    const writes = [], checks = [];
    page.on('request', request => {
        if (request.url().includes('/api/v1/')) {
            (request.method() === 'GET' ? checks : writes).push(request);
        }
    });
    const ready = page.getByRole('group', { name: /photo.png, .*Ready/ });
    await draft(page, 'describe my photo');
    await choose(page, image);
    await ready.first().getByRole('status', { name: 'Ready' }).waitFor();
    await button(page, 'Remove photo.png').waitFor();
    if (mode === 'fixture') await rejectedChoices(page, ready);
    assert.deepEqual(writes.map(r => r.method()), ['POST', 'PUT']);
    const [post, put] = writes;
    assert.equal(post.url(), origin + '/api/v1/uploads');
    assert.deepEqual(post.postDataJSON(), { filename: image.name, media_type: image.mimeType, size_bytes: png.length });
    assert.equal(await put.headerValue('content-length'), String(png.length));
    const id = put.url().split('/').pop();
    assert.equal(put.url(), `${post.url()}/${id}`);
    await tap(button(page, 'Send'));
    await page.getByText('received image').first().waitFor();
    const prompts = frames.slice(start).filter(f => f.method === 'run/prompt').map(f => f.params);
    assert.equal(prompts.length, 1);
    assert.equal(prompts[0].text, 'describe my photo');
    assert.deepEqual(prompts[0].attachments, [{ blob_id: id }]);
    const { data } = await (await page.request.get(put.url())).json();
    assert.equal(data.state, 'retained');
    assert.equal(data.submission_id, prompts[0].submission_id);
    assert.deepEqual(await (await page.request.get(`${origin}/api/v1/media/${data.media_id}`)).body(), png);
    await ready.first().waitFor({ state: 'detached' });
    assert.deepEqual(errors, []);
    if (mode === 'live') return;

    // Retry a lost reservation with the same idempotency key.
    await page.route(post.url(), route => route.abort('failed'), { times: 1 });
    await choose(page, image);
    const retry = page.getByRole('button', { name: 'Retry photo.png' });
    await retry.waitFor();
    await tap(retry);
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
    await tap(reupload);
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

    const route = `${origin}/api/v1/pasted-files?*`;
    await page.route(route, r => r.abort('failed'), { times: 1 });
    await gesture(page, 'paste', true);
    await page.getByText(/File upload failed/).first().waitFor();
    for (const kind of ['paste', 'drop']) {
        const response = page.waitForResponse(route);
        await gesture(page, kind, true);
        assert.equal((await response).status(), 201);
        await page.getByRole('button', { name: 'Send', exact: true, disabled: false }).waitFor();
    }
    await tap(button(page, 'Send'));
    await transcript(page).getByText('received files').first().waitFor();
    const mixed = frames.filter(f => f.method === 'run/prompt').at(-1).params;
    assert.equal(mixed.attachments.length, 3);
    assert.equal(mixed.text.match(/fallback text/g)?.length, 1);
    assert(mixed.text.includes('[Pasted file: attachments/notes.txt]'));
    assert(mixed.text.includes('[Pasted file: attachments/notes-1.txt]'));
    assert.deepEqual(errors.filter(e => !e.includes('net::ERR_FAILED')), []);
    errors.length = 0;
    await shareSheet(page, frames, origin);
    assert.deepEqual(errors, []);
}

async function shareSheet(page, frames, origin) {
    // Installed web share targets receive a multipart navigation from the OS.
    const navigation = page.waitForEvent('framenavigated', { predicate: frame => frame === page.mainFrame() });
    await page.evaluate(async () => {
        await navigator.serviceWorker.ready;
        const manifest = await (await fetch(document.querySelector('link[rel=manifest]').href)).json();
        const { action, method, enctype, params } = manifest.share_target;
        const form = Object.assign(document.createElement('form'), { action, method, enctype });
        const data = new DataTransfer();
        data.items.add(new File(['report'], 'report.pdf', { type: 'application/pdf' }));
        const input = Object.assign(document.createElement('input'), {
            type: 'file', name: params.files[0].name, files: data.files,
        });
        form.append(input);
        document.body.append(form);
        form.submit();
    });
    await navigation;
    await connected(page);
    await tap(button(page, 'Open sessions'));
    await tap(button(page, 'New session'));
    const response = page.waitForResponse(`${origin}/api/v1/pasted-files?*`);
    await tap(button(page, 'Attach shared files'));
    assert.equal((await response).status(), 201);
    await tap(page.getByRole('button', { name: 'Send', exact: true, disabled: false }));
    await transcript(page).getByText('received share').first().waitFor();
    assert.equal(frames.filter(f => f.method === 'run/prompt').at(-1).params.text,
        '[Pasted file: attachments/report.pdf]');
}

// Touch the real canvas at the bounds of Rune's click-through accessibility mirror.
const button = (page, name) => page.getByRole('button', { name, exact: true });
async function tap(control) {
    // Forced taps bypass Playwright's stability check, so wait until the
    // mirror stops moving after a gesture changed the composer or tray.
    await control.scrollIntoViewIfNeeded();
    let previous = null;
    for (let i = 0; i < 80; i++) {
        const box = await control.boundingBox();
        if (box && previous && box.x === previous.x && box.y === previous.y
            && box.width === previous.width && box.height === previous.height) {
            break;
        }
        previous = box;
        await new Promise(resolve => setTimeout(resolve, 25));
    }
    await control.tap({ force: true });
}
const editor = page => page.getByRole('group', { name: 'Composer' }).getByRole('textbox', { name: 'Message' });
const transcript = page => page.getByRole('region', { name: 'Transcript' });
const connected = page => page.getByText('Connected', { exact: true }).first().waitFor();

async function draft(page, text) {
    await tap(editor(page));
    await page.waitForFunction(() => document.activeElement.matches('textarea, input'));
    await page.keyboard.insertText(text);
    await page.getByRole('button', { name: 'Send', exact: true, disabled: false }).waitFor();
}

async function openSession(browser, origin, mode, errors, sessionID) {
    const page = await browser.newPage({
        ignoreHTTPSErrors: mode === 'fixture' || mode === 'refused',
        isMobile: true, hasTouch: true,
        viewport: { width: 390, height: 844 },
    });
    const frames = [], asks = [], sockets = [];
    page.on('pageerror', e => errors.push(e.message));
    page.on('console', msg => { if (msg.type() === 'error') errors.push(msg.text()); });
    page.on('websocket', ws => {
        sockets.push(ws);
        if (ws.url() !== origin.replace('https:', 'wss:') + '/ws') errors.push(ws.url());
        ws.on('framesent', frame => frames.push(JSON.parse(frame.payload)));
        ws.on('framereceived', frame => {
            const message = JSON.parse(frame.payload);
            if (message.method === 'permission/ask') asks.push(message);
        });
    });
    // Retain real browser TLS, upgrades and framing. For the second cut,
    // hide all incoming messages after Send, including its acknowledgement.
    await page.addInitScript(() => {
        window.WebSocket = class extends WebSocket {
            constructor(...args) {
                super(...args);
                window.socket = this;
                this.addEventListener('message', event => {
                    if (this.lost) event.stopImmediatePropagation();
                });
            }
        };
    });
    if (mode === 'forbidden') {
        const response = await page.goto(origin + '/');
        assert.equal(response.status(), 403);
        assert.equal(await page.locator('canvas').count(), 0);
        assert.equal(sockets.length, 0);
        return { page };
    }
    const wasm = page.waitForResponse(origin + '/app-webgl_bg.wasm');
    const response = await page.goto(origin + '/?renderer=webgl');
    assert.equal(response.status(), 200);
    assert.equal(await page.title(), 'Derby');
    assert.equal((await wasm).status(), 200);
    assert.equal((await wasm).headers()['content-type'], 'application/wasm');
    await page.locator('canvas[data-rune-canvas]').first().waitFor();
    if (mode === 'refused') {
        await page.getByText(/Refused · Cannot verify WebSocket upgrade/).first().waitFor();
        assert.equal(sockets.length, 1);
        assert.equal(frames.length, 0);
        assert.deepEqual(errors.filter(e => !e.includes('WebSocket connection to')), []);
        return { page };
    }
    await connected(page);
    await tap(button(page, 'Open sessions'));
    await button(page, 'Appearance').waitFor();
    await button(page, 'New session').waitFor();
    if (!sessionID) {
        if (mode === 'fixture') {
            await tap(page.getByRole('listitem').first());
            await transcript(page).getByText('seed answer').first().waitFor();
            await transcript(page).getByText('seed question').first().waitFor();
            assert.equal(await transcript(page).getByText('seed question', { exact: true }).count(), 1);
            await tap(button(page, 'Open sessions'));
        }
        await tap(button(page, 'New session'));
        await transcript(page).getByText('Type a message to start').first().waitFor();
        await draft(page, 'browser question');
        await tap(button(page, 'Send'));
    } else {
        await tap(page.getByRole('listitem', { name: /browser-question/ }));
    }
    await transcript(page).getByText('fixture answer').first().waitFor();
    await transcript(page).getByText('browser question', { exact: true }).waitFor();
    await editor(page).waitFor();
    await button(page, 'Add attachment').waitFor();
    const methods = frames.map(f => f.method);
    assert(methods.includes('poo/initialize') && methods.includes('session/list'));
    assert(methods.includes(sessionID ? 'session/attach' : 'session/create'));
    if (sessionID) assert(frames.some(f => f.method === 'session/attach' && f.params.session_id === sessionID));
    return { page, frames, asks, sockets };
}

async function reconnect(client) {
    const { page, frames, sockets } = client;
    const before = frames.length;
    const replacement = page.waitForEvent('websocket');
    await page.evaluate(() => window.socket.close());
    await replacement;
    await connected(page);
    const calls = frames.slice(before);
    assert.equal(calls.filter(f => f.method === 'poo/initialize').length, 1);
    assert(calls.some(f => f.method === 'session/attach' && f.params.after_seq > 0));
    assert.equal(sockets.filter(s => !s.isClosed()).length, 1);
}

async function decide(actor, observer, decision, answer) {
    const control = button(actor.page, decision);
    await control.waitFor();
    await button(observer.page, decision).waitFor();
    const ask = actor.asks.at(-1);
    assert(ask.params.ask_id);
    assert.equal(ask.params.ask_id, observer.asks.at(-1).params.ask_id);
    await tap(control);
    const outcome = decision === 'Allow' ? 'Allowed' : 'Denied';
    for (const { page } of [actor, observer]) {
        await transcript(page).getByText(answer).first().waitFor();
        await transcript(page).getByText('Permission · ' + outcome, { exact: true }).waitFor();
        assert.equal(await transcript(page).getByText(/on another client/).count(), 0);
        for (const name of ['Allow', 'Deny']) assert.equal(await button(page, name).count(), 0);
    }
    assert.equal(actor.frames.filter(f => f.id === ask.id && f.result).length, 1);
}

async function permissions(primary, witness) {
    const { page } = primary;
    const before = primary.frames.length;
    await draft(page, 'preserved draft');
    await draft(witness.page, 'first write');
    await tap(button(witness.page, 'Send'));
    await button(page, 'Deny').waitFor();
    for (const client of [primary, witness]) {
        await transcript(client.page).getByText('first write', { exact: true }).waitFor();
    }
    await reconnect(primary);
    await transcript(page).getByText('first write', { exact: true }).waitFor();
    await decide(witness, primary, 'Deny', 'first turn complete');

    await page.evaluate(() => { window.socket.lost = true; });
    await tap(button(page, 'Send'));
    await button(witness.page, 'Allow').waitFor();
    await reconnect(primary);
    for (const client of [primary, witness]) {
        await transcript(client.page).getByText('preserved draft', { exact: true }).waitFor();
    }
    await decide(primary, witness, 'Allow', 'second turn complete');
    for (const client of [primary, witness]) {
        assert.equal(client.frames.filter(f => f.result).length, 1);
        for (const text of ['fixture answer', 'first turn complete', 'second turn complete']) {
            assert.equal(await transcript(client.page).getByText(text, { exact: true }).count(), 1);
        }
    }
    assert.deepEqual(primary.frames.slice(before).filter(f => f.method === 'run/prompt').map(f => f.params.text), ['preserved draft']);
    console.log('Two reattachments, one uncertain send, two permission decisions');
}

async function smoke(origin, shot, mode) {
    const args = ['--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader'];
    if (mode === 'fixture' || mode === 'refused') {
        args.push(`--ignore-certificate-errors-spki-list=${process.env.DERBY_BROWSER_TEST_SPKI}`);
    }
    const browser = await chromium.launch({
        channel: 'chromium',
        args,
    });
    const errors = [];
    try {
        const primary = await openSession(browser, origin, mode, errors);
        const { page, frames } = primary;
        await page.screenshot({ path: shot });
        if (mode === 'refused' || mode === 'forbidden') return;
        const sessionID = frames.find(f => f.method === 'run/prompt').params.session_id;
        assert(sessionID);
        const witness = await openSession(browser, origin, mode, errors, sessionID);
        await permissions(primary, witness);
        await witness.page.close();
        assert.deepEqual(errors, []);
        await tap(button(page, 'Open sessions'));
        await tap(button(page, 'New session'));
        await transcript(page).getByText('Type a message to start').first().waitFor();
        await uploads(page, origin, frames, errors, mode);
    } catch (err) {
        for (const context of browser.contexts()) {
            for (const page of context.pages()) console.log(errors, await page.locator('body').ariaSnapshot());
        }
        throw err;
    } finally {
        await browser.close();
    }
}

smoke(...process.argv.slice(2)).catch(error => { console.error(error); process.exitCode = 1; });
