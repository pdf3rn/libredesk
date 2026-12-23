// Account lockout, through the API. CI sets
// rate_limit.login_lockout.max_attempts to 3; the loops below stop at the first 429, so the spec
// also passes with the default of 10.
describe('API: account security', () => {
  const stamp = Date.now()
  const password = 'Lockout-pass-123!'
  const lockedEmail = `locked.${stamp}@example.com`
  const twoFactorEmail = `twofa.${stamp}@example.com`
  const agentIds = []

  // signIn posts the login form without the session of the System user.
  const signIn = (email, pass) =>
    cy.request({
      method: 'POST',
      url: '/api/v1/auth/login',
      body: { email, password: pass },
      failOnStatusCode: false
    })

  const createAgent = (email) =>
    cy.api('POST', '/api/v1/agents', {
      first_name: 'Security', email, roles: ['Agent'], send_welcome_email: false
    }).then(({ body }) => {
      const id = body.data.id
      agentIds.push(id)
      return cy.api('PUT', `/api/v1/agents/${id}`, {
        first_name: 'Security', email, roles: ['Agent'], enabled: true, new_password: password
      }).then(() => id)
    })

  // failUntilLocked repeats a failing request until the account is locked. The code check has a
  // shorter pause of its own that also answers 429, but without Retry-After.
  const failUntilLocked = (attempt, left = 15) => {
    expect(left, 'locked before running out of attempts').to.be.greaterThan(0)
    return attempt().then((res) => {
      if (res.status === 429 && res.headers['retry-after']) return res
      expect(res.status).to.be.oneOf([400, 401, 403, 429])
      return failUntilLocked(attempt, left - 1)
    })
  }

  before(() => {
    cy.login()
    createAgent(lockedEmail)
    createAgent(twoFactorEmail)
  })

  after(() => {
    cy.clearCookies()
    cy.login()
    agentIds.forEach((id) => cy.api('DELETE', `/api/v1/agents/${id}`, undefined, { failOnStatusCode: false }))
  })

  it('locks the account after repeated wrong passwords, even for the right one', () => {
    cy.clearCookies()
    failUntilLocked(() => signIn(lockedEmail, 'wrong-password')).then((res) => {
      expect(Number(res.headers['retry-after'])).to.be.greaterThan(0)
    })
    signIn(lockedEmail, password).then(({ status, headers }) => {
      expect(status).to.eq(429)
      expect(Number(headers['retry-after'])).to.be.greaterThan(0)
    })
    // The lock is per account: other users still sign in.
    signIn(twoFactorEmail, password).its('status').should('eq', 200)
  })

  // twoFactor.cy.js covers the two-factor flow itself; this is what our account lockout adds to it.
  it('locks the user after wrong two-factor codes, at the password step too', () => {
    cy.clearCookies()
    signIn(twoFactorEmail, password).its('status').should('eq', 200)
    cy.api('POST', '/api/v1/users/me/2fa/setup', { password }).then(({ body }) => {
      cy.task('totpCode', body.data.secret).then((code) => {
        cy.api('POST', '/api/v1/users/me/2fa/enable', { code, password }).its('status').should('eq', 200)
      })
    })

    cy.clearCookies()
    failUntilLocked(() =>
      signIn(twoFactorEmail, password).then((res) => {
        if (res.status !== 200) return res
        expect(res.body.data.two_factor_required).to.eq(true)
        return cy.request({
          method: 'POST',
          url: '/api/v1/auth/2fa/verify',
          body: { code: '000000' },
          failOnStatusCode: false
        })
      })
    )
    signIn(twoFactorEmail, password).then(({ status, headers }) => {
      expect(status).to.eq(429)
      expect(Number(headers['retry-after'])).to.be.greaterThan(0)
    })
  })

  it('lets an admin reset the second factor', () => {
    cy.clearCookies()
    cy.login()
    const id = agentIds[1]
    cy.api('DELETE', `/api/v1/agents/${id}/2fa`).its('status').should('eq', 200)
  })
})
