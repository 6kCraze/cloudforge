# Processing Studio demo

Start the application from the [README](../README.md#quick-start-windows). Use the included sample images and one worker. Do not show local credentials or file paths in a recording.

1. Open `/studio`. Choose **Resize to fit**, set 120 × 120, and select two sample images. Submit. Show the saved counts and download an output; its dimensions should fit the bounds without stretching.
2. For a deterministic resume demo, select two sample files and create a manifest without uploading from the command line using the documented [batch API](processing-studio-batches.md). Upload only its first item. Open `/studio?batch=<batch-id>`. The first row is retained; reselect the remaining file, then seal the batch. Replaying an already accepted file through the API returns the same item/job rather than creating another. For a browser-only run, **Pause after current upload** works when inputs take long enough; tiny local files can finish before you click.
3. Choose **Convert format**, set JPEG quality and a background, and use `samples/orbit-study.png`. Download the JPEG. Explain why a transparent source needs a background for JPEG.
4. Finish on the architecture view: PostgreSQL is the durable record, RabbitMQ delivers notifications, and only the current attempt can commit the output. Small jobs may finish between polls. The architecture animation is illustrative.

## Interview prompts

- **Why an outbox?** Committing a job and its publish intent together avoids accepting work without a durable notification to send.
- **Exactly once?** No. Duplicate delivery and even duplicate computation are possible. A database claim and attempt fence prevent a stale worker from winning.
- **What does “resume” save?** The manifest, accepted inputs, and their original job IDs. The browser doesn't retain source file bytes, so the user reselects missing files.
- **Why separate submission from processing?** Workers can finish early accepted items while other files are still missing. A batch isn't complete until it is sealed and all jobs are terminal.
- **What would you improve next?** Authentication and shared object storage before multi-user hosting; safe orphan reconciliation before raising storage limits. Keep these as limitations, not features.


## Repeat the browser smoke test (optional)

Use existing isolated test credentials, an installed Chromium browser, and Node 22 or newer. Leave the normal application stopped. The test creates a synthetic batch in the test namespace, drives a fresh headless browser, and removes its own test data.

~~~powershell
. .\scripts\load-test-env.ps1
$env:CLOUDFORGE_TEST_CHROMIUM = 'C:\Program Files\Google\Chrome\Application\chrome.exe'
$env:GOMAXPROCS = '2'
go test -p 1 -tags=integration ./internal/system -run '^TestProcessingStudioBrowserResume$' -count=1 -v
~~~
