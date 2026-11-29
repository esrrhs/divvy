// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import DOMPurify from 'dompurify'

describe('rich reply sanitizer', () => {
  it('keeps data-URL images but strips scripts and inline styles', () => {
    const clean = DOMPurify.sanitize(
      '<p style="color:red">hi<script>alert(1)</script><img src="data:image/png;base64,AAAA" /></p>',
      {
        USE_PROFILES: { html: true },
        FORBID_ATTR: ['style'],
        ADD_DATA_URI_TAGS: ['img'],
      },
    )
    expect(clean).not.toContain('<script')
    expect(clean).not.toContain('style=')
    expect(clean).toContain('data:image/png;base64,AAAA')
  })
})
