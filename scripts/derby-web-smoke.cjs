const assert = require('node:assert/strict');
const { chromium } = require('playwright-core');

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
        const errors = [], methods = [];
        page.on('pageerror', e => errors.push(e.message));
        page.on('console', msg => { if (msg.type() === 'error') errors.push(msg.text()); });
        page.on('websocket', ws => {
            if (ws.url() !== origin.replace('https:', 'wss:') + '/ws') errors.push(ws.url());
            ws.on('framesent', frame => methods.push(JSON.parse(frame.payload).method));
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
        await page.getByRole('button', { name: 'Add attachment', exact: true }).tap({ force: true });
        await page.getByText(/NotImplementedOnWeb/).first().waitFor();
        assert.deepEqual(errors, []);
        await page.reload();
        await page.getByText(/Cannot verify WebSocket upgrade/).first().waitFor();
        assert.deepEqual(errors.filter(e => !e.includes('WebSocket connection to')), []);
    } finally {
        await browser.close();
    }
}

smoke(...process.argv.slice(2)).catch(error => { console.error(error); process.exitCode = 1; });
