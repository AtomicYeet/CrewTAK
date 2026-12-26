// CrewTAK smoke test. Runs in CI against a throwaway container started from
// the freshly built image, seeds a test account with a few tasks, and saves
// screenshots plus visible page text for review.
import fs from 'node:fs'

import { chromium } from 'playwright'

const BASE = process.env.BASE_URL || 'http://localhost:2021'
const OUT = process.env.OUT_DIR || 'smoke-out'
const USER = { username: 'crewtest', password: 'smoke-test-pass-1', email: 'crewtest@example.com', displayName: 'Crew Test' }

fs.mkdirSync(OUT, { recursive: true })
const report = []
const log = (...a) => {
  const line = a.join(' ')
  console.log(line)
  report.push(line)
  // Written as we go so a crash still leaves a readable report.
  fs.appendFileSync(`${OUT}/report.txt`, line + '\n')
}
fs.writeFileSync(`${OUT}/report.txt`, '')
const crashed = e => {
  log('SMOKE CRASHED:', e?.stack || String(e))
  process.exit(1)
}
process.on('uncaughtException', crashed)
process.on('unhandledRejection', crashed)

const api = async (path, opts = {}, token) => {
  const res = await fetch(`${BASE}/api/v1${path}`, {
    ...opts,
    headers: {
      'Content-Type': 'application/json',
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...(opts.headers || {}),
    },
  })
  const text = await res.text()
  let body
  try {
    body = JSON.parse(text)
  } catch {
    body = text
  }
  if (!res.ok) log(`API ${opts.method || 'GET'} ${path} -> ${res.status} ${text.slice(0, 200)}`)
  return body
}

const at = (dayOffset, h, m) => {
  const d = new Date()
  d.setDate(d.getDate() + dayOffset)
  d.setHours(h, m, 0, 0)
  return d.toISOString()
}

// --- seed data -------------------------------------------------------------
await api('/auth/', { method: 'POST', body: JSON.stringify(USER) })
const login = await api('/auth/login', {
  method: 'POST',
  body: JSON.stringify({ username: USER.username, password: USER.password }),
})
const token = login.access_token || login.token
log('login ok:', Boolean(token))

// --- crew users: plain usernames, admin-role management, signup closed ----
{
  const rawStatus = async (path, opts = {}, tok) => {
    const res = await fetch(`${BASE}/api/v1${path}`, {
      ...opts,
      headers: { 'Content-Type': 'application/json', ...(tok ? { Authorization: `Bearer ${tok}` } : {}) },
    })
    return res.status
  }
  const signup2 = await rawStatus('/auth/', { method: 'POST', body: JSON.stringify({ username: 'stranger', password: 'stranger-pass-1', email: 'stranger@example.com' }) })
  log('SIGNUP CLOSED:', signup2 === 403 ? 'OK' : `FAIL (${signup2})`)

  const made = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokemember', displayName: 'Smoke Member', password: 'member-pass-1' }) }, token)
  log('CREW USER USERNAME:', made?.res?.username, made?.res?.username === 'smokemember' ? 'OK' : 'FAIL')
  const dupe = await rawStatus('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokemember', password: 'member-pass-1' }) }, token)
  log('CREW USER DUPLICATE REJECTED:', dupe === 409 ? 'OK' : `FAIL (${dupe})`)

  const mLogin = await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'SmokeMember', password: 'member-pass-1' }) })
  const mToken = mLogin.access_token || mLogin.token
  log('CREW USER PLAIN LOGIN (any case):', mToken ? 'OK' : 'FAIL')

  const asMember = await rawStatus('/users/subaccounts', {}, mToken)
  log('MEMBER CANNOT MANAGE USERS:', asMember === 403 ? 'OK' : `FAIL (${asMember})`)

  await api('/circles/members/role', { method: 'PUT', body: JSON.stringify({ memberId: made?.res?.id, role: 'admin' }) }, token)
  const listed = await api('/users/subaccounts', {}, mToken)
  log('PROMOTED ADMIN CAN LIST USERS:', Array.isArray(listed?.res) ? 'OK' : 'FAIL')
  const made2 = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokesecond', password: 'second-pass-1' }) }, mToken)
  log('PROMOTED ADMIN CAN ADD USER:', made2?.res?.username === 'smokesecond' ? 'OK' : 'FAIL')
  const reset = await rawStatus('/users/subaccounts/password', { method: 'PUT', body: JSON.stringify({ childUserId: made2?.res?.id, password: 'second-pass-2' }) }, mToken)
  const relog = await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokesecond', password: 'second-pass-2' }) })
  log('PROMOTED ADMIN CAN RESET PASSWORD:', reset === 200 && (relog.access_token || relog.token) ? 'OK' : `FAIL (${reset})`)
  const del = await rawStatus(`/users/subaccounts/${made2?.res?.id}`, { method: 'DELETE' }, mToken)
  log('PROMOTED ADMIN CAN DELETE USER:', del === 200 ? 'OK' : `FAIL (${del})`)

  // Crew shift (A/B/C/Ops/Chief) shown under each person's name.
  const madeC = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokeshift', displayName: 'Smoke Shift', password: 'shift-pass-1', crewShift: 'c' }) }, token)
  log('CREW SHIFT ON CREATE:', madeC?.res?.crewShift === 'C' ? 'OK' : `FAIL (${JSON.stringify(madeC?.res)})`)
  const setShift = await rawStatus('/users/subaccounts/shift', { method: 'PUT', body: JSON.stringify({ userId: made?.res?.id, crewShift: 'CHIEF' }) }, token)
  const badShift = await rawStatus('/users/subaccounts/shift', { method: 'PUT', body: JSON.stringify({ userId: made?.res?.id, crewShift: 'D' }) }, token)
  const listedShift = ((await api('/users/subaccounts', {}, token))?.res || []).find(u => u.id === made?.res?.id)
  const memberShift = ((await api('/circles/members', {}, token))?.res || []).find(m => m.userId === madeC?.res?.id)
  log('CREW SHIFT SET:', setShift === 200 && listedShift?.crewShift === 'CHIEF' ? 'OK' : `FAIL (${setShift} ${listedShift?.crewShift})`,
    '| bad value rejected:', badShift === 400 ? 'OK' : `FAIL (${badShift})`,
    '| on crew members:', memberShift?.crewShift === 'C' ? 'OK' : `FAIL (${memberShift?.crewShift})`)
  // Move them to B, then check an ordinary member can't change shifts.
  await api('/users/subaccounts/shift', { method: 'PUT', body: JSON.stringify({ userId: madeC?.res?.id, crewShift: 'B' }) }, token)
  const memberCannotSet = await rawStatus('/users/subaccounts/shift', { method: 'PUT', body: JSON.stringify({ userId: madeC?.res?.id, crewShift: 'A' }) }, (await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokeshift', password: 'shift-pass-1' }) })).access_token)
  log('CREW SHIFT MEMBER CANNOT SET:', memberCannotSet === 403 ? 'OK' : `FAIL (${memberCannotSet})`)

  // Crew role (Crew / Manager / Admin) set on Crew Users (added 15 Nov 2026).
  const madeR = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokerole', displayName: 'Smoke Role', password: 'role-pass-1', role: 'manager' }) }, token)
  const roleMember = ((await api('/circles/members', {}, token))?.res || []).find(m => m.userId === madeR?.res?.id)
  log('CREW ROLE ON CREATE:', madeR?.res?.role === 'manager' && roleMember?.role === 'manager' ? 'OK' : `FAIL (${madeR?.res?.role} ${roleMember?.role})`)
  const badCreate = await rawStatus('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokebadrole', password: 'role-pass-1', role: 'owner' }) }, token)
  log('CREW ROLE BAD ON CREATE REJECTED:', badCreate === 400 ? 'OK' : `FAIL (${badCreate})`)
  const setRole = await rawStatus('/users/subaccounts/role', { method: 'PUT', body: JSON.stringify({ userId: madeR?.res?.id, role: 'admin' }) }, token)
  const listedRole = ((await api('/users/subaccounts', {}, token))?.res || []).find(u => u.id === madeR?.res?.id)
  const badRole = await rawStatus('/users/subaccounts/role', { method: 'PUT', body: JSON.stringify({ userId: madeR?.res?.id, role: 'owner' }) }, token)
  log('CREW ROLE SET:', setRole === 200 && listedRole?.role === 'admin' ? 'OK' : `FAIL (${setRole} ${listedRole?.role})`,
    '| bad value rejected:', badRole === 400 ? 'OK' : `FAIL (${badRole})`)
  await api('/users/subaccounts/role', { method: 'PUT', body: JSON.stringify({ userId: madeR?.res?.id, role: 'member' }) }, token)
  const shiftToken = (await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokeshift', password: 'shift-pass-1' }) })).access_token
  const memberCannotRole = await rawStatus('/users/subaccounts/role', { method: 'PUT', body: JSON.stringify({ userId: madeR?.res?.id, role: 'admin' }) }, shiftToken)
  log('CREW ROLE MEMBER CANNOT SET:', memberCannotRole === 403 ? 'OK' : `FAIL (${memberCannotRole})`)

  // Optional email on each crew login (added 21 Nov 2026): set on create or
  // from Crew Users, lowercased, unique, empty clears it.
  const madeE = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokeemail', password: 'email-pass-1', email: ' Smoke.Email@Example.com ' }) }, token)
  log('CREW EMAIL ON CREATE:', madeE?.res?.email === 'smoke.email@example.com' ? 'OK' : `FAIL (${JSON.stringify(madeE?.res)})`)
  const noEmail = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokenoemail', password: 'email-pass-1' }) }, token)
  log('CREW EMAIL OPTIONAL:', noEmail?.res?.username === 'smokenoemail' && !noEmail?.res?.email ? 'OK' : `FAIL (${JSON.stringify(noEmail?.res)})`)
  const badEmail = await rawStatus('/users/subaccounts/email', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, email: 'not-an-email' }) }, token)
  const dupeEmail = await rawStatus('/users/subaccounts/email', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, email: 'SMOKE.EMAIL@example.com' }) }, token)
  const dupeOwner = await rawStatus('/users/subaccounts/email', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, email: USER.email }) }, token)
  const setEmail = await rawStatus('/users/subaccounts/email', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, email: 'no.email@example.com' }) }, token)
  const listedEmail = ((await api('/users/subaccounts', {}, token))?.res || []).find(u => u.id === noEmail?.res?.id)
  log('CREW EMAIL SET:', setEmail === 200 && listedEmail?.email === 'no.email@example.com' ? 'OK' : `FAIL (${setEmail} ${listedEmail?.email})`,
    '| bad rejected:', badEmail === 400 ? 'OK' : `FAIL (${badEmail})`,
    '| duplicate rejected:', dupeEmail === 409 && dupeOwner === 409 ? 'OK' : `FAIL (${dupeEmail} ${dupeOwner})`)
  const clearEmail = await rawStatus('/users/subaccounts/email', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, email: '' }) }, token)
  const clearedEmail = ((await api('/users/subaccounts', {}, token))?.res || []).find(u => u.id === noEmail?.res?.id)
  log('CREW EMAIL CLEAR:', clearEmail === 200 && !clearedEmail?.email ? 'OK' : `FAIL (${clearEmail} ${clearedEmail?.email})`)
  const memberCannotEmail = await rawStatus('/users/subaccounts/email', { method: 'PUT', body: JSON.stringify({ userId: madeE?.res?.id, email: 'x@example.com' }) }, shiftToken)
  log('CREW EMAIL MEMBER CANNOT SET:', memberCannotEmail === 403 ? 'OK' : `FAIL (${memberCannotEmail})`)

  // Rank, qualifications and hire date on each crew login (added 22 Nov
  // 2026): set on create or from the Crew Users row; hire dates feed the
  // seniority list on /schedule (read from /circles/members).
  const madeRk = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokerank', displayName: 'Smoke Rank', password: 'rank-pass-1', crewRank: 'captain', qualifications: ['emt', 'ARFF_FF', 'EMT'], hireDate: '2012-09-15' }) }, token)
  log('CREW RANK ON CREATE:', madeRk?.res?.crewRank === 'CAPTAIN' && JSON.stringify(madeRk?.res?.qualifications) === '["ARFF_FF","EMT"]' && madeRk?.res?.hireDate === '2012-09-15' ? 'OK' : `FAIL (${JSON.stringify(madeRk?.res)})`)
  const badCreateRank = await rawStatus('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokebadrank', password: 'rank-pass-1', crewRank: 'LIEUTENANT' }) }, token)
  const setRank = await rawStatus('/users/subaccounts/rank', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, crewRank: 'ops_lead' }) }, token)
  const badRank = await rawStatus('/users/subaccounts/rank', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, crewRank: 'GENERAL' }) }, token)
  const setQuals = await rawStatus('/users/subaccounts/qualifications', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, qualifications: ['DO_PUMPER', 'DO_ARFF'] }) }, token)
  const badQuals = await rawStatus('/users/subaccounts/qualifications', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, qualifications: ['PARAMEDIC'] }) }, token)
  const setHire = await rawStatus('/users/subaccounts/hire-date', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, hireDate: '2019-03-04' }) }, token)
  const badHire = await rawStatus('/users/subaccounts/hire-date', { method: 'PUT', body: JSON.stringify({ userId: noEmail?.res?.id, hireDate: '2019-02-30' }) }, token)
  const listedRk = ((await api('/users/subaccounts', {}, token))?.res || []).find(u => u.id === noEmail?.res?.id)
  log('CREW RANK SET:', setRank === 200 && listedRk?.crewRank === 'OPS_LEAD' ? 'OK' : `FAIL (${setRank} ${listedRk?.crewRank})`,
    '| quals:', setQuals === 200 && JSON.stringify(listedRk?.qualifications) === '["DO_ARFF","DO_PUMPER"]' ? 'OK' : `FAIL (${setQuals} ${JSON.stringify(listedRk?.qualifications)})`,
    '| hire date:', setHire === 200 && listedRk?.hireDate === '2019-03-04' ? 'OK' : `FAIL (${setHire} ${listedRk?.hireDate})`,
    '| bad rejected:', [badCreateRank, badRank, badQuals, badHire].every(x => x === 400) ? 'OK' : `FAIL (${badCreateRank} ${badRank} ${badQuals} ${badHire})`)
  const memberCannotRank = await rawStatus('/users/subaccounts/rank', { method: 'PUT', body: JSON.stringify({ userId: madeRk?.res?.id, crewRank: 'CHIEF' }) }, shiftToken)
  const memberCannotHire = await rawStatus('/users/subaccounts/hire-date', { method: 'PUT', body: JSON.stringify({ userId: madeRk?.res?.id, hireDate: '2000-01-01' }) }, shiftToken)
  log('CREW RANK MEMBER CANNOT SET:', memberCannotRank === 403 && memberCannotHire === 403 ? 'OK' : `FAIL (${memberCannotRank} ${memberCannotHire})`)
  const membersRk = ((await api('/circles/members', {}, shiftToken))?.res || []).find(m => m.userId === madeRk?.res?.id)
  log('CREW RANK ON MEMBERS LIST:', membersRk?.hireDate === '2012-09-15' && membersRk?.crewRank === 'CAPTAIN' && membersRk?.crewQuals === 'ARFF_FF,EMT' ? 'OK' : `FAIL (${JSON.stringify(membersRk)})`)
  // Union member (IAFF Union module): off by default, admins tick it.
  const madeU = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokeunion', password: 'union-pass-1', unionMember: true }) }, token)
  const setUnion = await rawStatus('/users/subaccounts/union', { method: 'PUT', body: JSON.stringify({ userId: madeC?.res?.id, unionMember: true }) }, token)
  const memberCannotUnion = await rawStatus('/users/subaccounts/union', { method: 'PUT', body: JSON.stringify({ userId: madeRk?.res?.id, unionMember: true }) }, shiftToken)
  const listedU = ((await api('/users/subaccounts', {}, token))?.res || [])
  const shiftProfile = (await api('/users/profile', {}, shiftToken))?.res
  const membersU = ((await api('/circles/members', {}, token))?.res || []).find(m => m.userId === madeC?.res?.id)
  log('CREW UNION MEMBER:', madeU?.res?.unionMember === true && setUnion === 200 && listedU.find(u => u.id === madeC?.res?.id)?.unionMember === true && listedU.find(u => u.id === madeRk?.res?.id)?.unionMember === false ? 'OK' : `FAIL (${JSON.stringify(madeU?.res)} ${setUnion})`,
    '| profile:', shiftProfile?.unionMember === true ? 'OK' : 'FAIL',
    '| members list:', membersU?.unionMember === true ? 'OK' : 'FAIL',
    '| crew cannot set:', memberCannotUnion === 403 ? 'OK' : `FAIL (${memberCannotUnion})`)
  await rawStatus(`/users/subaccounts/${madeU?.res?.id}`, { method: 'DELETE' }, token)

  // Force list + OT log (Schedule module, added 28 Nov 2026). A/B/C crew
  // only, least OT hours this year first; holdovers under 4 h are a Hold,
  // 4 h or more OT Forced. Smoke Shift (B) has no OT.
  {
    const year = new Date().getFullYear()
    const fa = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokeforcea', displayName: 'Smoke Force A', password: 'force-pass-1', crewShift: 'A', hireDate: '2015-01-01' }) }, token)
    const fc = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokeforcec', displayName: 'Smoke Force C', password: 'force-pass-1', crewShift: 'C', hireDate: '2020-01-01' }) }, token)
    const ot = (body, tok = token) => rawStatus('/crewtak/schedule/ot', { method: 'POST', body: JSON.stringify(body) }, tok)
    const okA = await ot({ userId: fa?.res?.id, workDate: `${year}-01-15`, hours: 24, kind: 'OT', note: 'Covering vacation' })
    const hold = await api('/crewtak/schedule/ot', { method: 'POST', body: JSON.stringify({ userId: fc?.res?.id, workDate: `${year}-02-10`, hours: 3.5, kind: 'HOLDOVER' }) }, token)
    const force = await api('/crewtak/schedule/ot', { method: 'POST', body: JSON.stringify({ userId: fc?.res?.id, workDate: `${year}-02-11`, hours: 5, kind: 'HOLDOVER', startTime: '07:00' }) }, token)
    log('OT LOG CREATE:', okA === 200 ? 'OK' : `FAIL (${okA})`,
      '| holdover 3.5 h is Hold:', hold?.res?.kind === 'HOLD' && hold?.res?.minutes === 210 ? 'OK' : `FAIL (${JSON.stringify(hold?.res)})`,
      '| holdover 5 h is OT Forced:', force?.res?.kind === 'OT_FORCED' ? 'OK' : `FAIL (${JSON.stringify(force?.res)})`)
    const badHours = await ot({ userId: fa?.res?.id, workDate: `${year}-01-15`, hours: 0, kind: 'OT' })
    const badDate = await ot({ userId: fa?.res?.id, workDate: `${year}-02-30`, hours: 24, kind: 'OT' })
    const memberCannot = await ot({ userId: fa?.res?.id, workDate: `${year}-01-16`, hours: 24, kind: 'OT' }, shiftToken)
    log('OT LOG CHECKS:', badHours === 400 && badDate === 400 ? 'OK' : `FAIL (${badHours} ${badDate})`,
      '| member cannot log:', memberCannot === 403 ? 'OK' : `FAIL (${memberCannot})`)

    const fl = (await api('/crewtak/schedule/forcelist', {}, shiftToken))?.res
    const order = (fl?.rows || []).map(r => r.name).join(',')
    log('FORCE LIST ORDER:', order === 'Smoke Shift,Smoke Force C,Smoke Force A' && fl?.rows?.[1]?.minutes === 510 ? 'OK' : `FAIL (${order} ${JSON.stringify(fl?.rows?.[1])})`,
      '| member sees it, cannot manage:', fl && fl.canManage === false ? 'OK' : `FAIL (${fl?.canManage})`)
    // Next forced skips the crew on duty: check a B day and an A day.
    const nextOn = {}
    for (let i = 0; i < 6; i++) {
      const d = new Date()
      d.setDate(d.getDate() + i)
      const iso = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
      const r = (await api(`/crewtak/schedule/forcelist?date=${iso}`, {}, token))?.res
      if (r?.onDuty) nextOn[r.onDuty] = r.nextForced?.name
    }
    log('FORCE LIST NEXT UP:', nextOn.B === 'Smoke Force C' && nextOn.A === 'Smoke Shift' && nextOn.C === 'Smoke Shift' ? 'OK' : `FAIL (${JSON.stringify(nextOn)})`)

    const loaded = (await api('/crewtak/schedule/test-data', { method: 'POST', body: '{}' }, token))?.res
    const withTest = (await api('/crewtak/schedule/forcelist', {}, token))?.res
    const memberCannotTest = await rawStatus('/crewtak/schedule/test-data', { method: 'POST', body: '{}' }, shiftToken)
    log('FORCE LIST TEST DATA LOAD:', loaded?.added > 0 && withTest?.testEntries === loaded?.added ? 'OK' : `FAIL (${JSON.stringify(loaded)} ${withTest?.testEntries})`,
      '| member cannot:', memberCannotTest === 403 ? 'OK' : `FAIL (${memberCannotTest})`)
    const cleared = (await api('/crewtak/schedule/test-data', { method: 'DELETE' }, token))?.res
    const after = (await api('/crewtak/schedule/forcelist', {}, token))?.res
    const aRow = (after?.rows || []).find(r => r.name === 'Smoke Force A')
    log('FORCE LIST TEST DATA CLEAR:', cleared?.removed === loaded?.added && after?.testEntries === 0 && aRow?.minutes === 1440 ? 'OK' : `FAIL (${JSON.stringify(cleared)} ${after?.testEntries} ${aRow?.minutes})`)
    const log1 = (await api(`/crewtak/schedule/ot?year=${year}`, {}, shiftToken))?.res || []
    log('OT LOG LIST:', log1.length === 3 && log1[0].workDate >= log1[2].workDate ? 'OK' : `FAIL (${log1.length})`)

    // Force list #1 log + optional email (added 9 Dec 2026): the newest row is
    // whoever is #1 now; test data never adds rows; email is off by default
    // and only admins/managers can switch it.
    const top = await api(`/crewtak/schedule/top-log?year=${year}`, {}, shiftToken)
    const topRows = top?.res || []
    log('FORCE TOP LOG:', topRows.length > 0 && topRows[0].name === after?.rows?.[0]?.name ? 'OK' : `FAIL (${JSON.stringify(topRows[0])} vs ${after?.rows?.[0]?.name})`,
      '| member sees no email status:', topRows.every(r => !r.emailStatus) && top?.canManage === false ? 'OK' : `FAIL (${JSON.stringify(topRows[0])})`)
    const s0 = (await api('/crewtak/schedule/settings', {}, token))?.res
    const memberSet = await rawStatus('/crewtak/schedule/settings', { method: 'PUT', body: JSON.stringify({ emailTop: true }) }, shiftToken)
    const s1 = (await api('/crewtak/schedule/settings', { method: 'PUT', body: JSON.stringify({ emailTop: true }) }, token))?.res
    const s2 = (await api('/crewtak/schedule/settings', { method: 'PUT', body: JSON.stringify({ emailTop: false }) }, token))?.res
    log('FORCE TOP EMAIL SETTING:', s0?.emailTop === false && s0?.canEdit === true && s1?.emailTop === true && s2?.emailTop === false ? 'OK' : `FAIL (${JSON.stringify([s0, s1, s2])})`,
      '| member cannot change:', memberSet === 403 ? 'OK' : `FAIL (${memberSet})`)
  }

  // Crew codes / join requests and impersonation are gone (15 Nov 2026).
  // Unknown paths fall through to the web app's index.html, so "gone" means
  // the answer is not the API's JSON.
  const isApi = async (path, opts, tok) => {
    const res = await fetch(`${BASE}/api/v1${path}`, { ...opts, headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${tok}` } })
    return (res.headers.get('content-type') || '').includes('application/json')
  }
  const joinApi = await isApi('/circles/join?invite_code=abc', { method: 'POST' }, shiftToken)
  const requestsApi = await isApi('/circles/members/requests', {}, token)
  const membersApi = await isApi('/circles/members', {}, token)
  log('CREW JOIN REMOVED:', !joinApi && !requestsApi && membersApi ? 'OK' : `FAIL (join ${joinApi}, requests ${requestsApi}, members ${membersApi})`)
  const impersonated = await fetch(`${BASE}/api/v1/users/profile`, { headers: { Authorization: `Bearer ${token}`, 'X-Impersonate-User-ID': String(madeR?.res?.id) } }).then(r => r.json()).catch(() => ({}))
  const viaChores = await fetch(`${BASE}/api/v1/chores/`, { headers: { Authorization: `Bearer ${shiftToken}`, 'X-Impersonate-User-ID': String(made?.res?.id) } }).then(r => r.status).catch(() => 0)
  log('IMPERSONATION IGNORED:', impersonated?.res?.username === USER.username && viaChores === 200 ? 'OK' : `FAIL (${impersonated?.res?.username} ${viaChores})`)
}

const chore = (name, frequencyType, nextDueDate, extra = {}) =>
  api(
    '/chores/',
    {
      method: 'POST',
      body: JSON.stringify({
        name,
        frequencyType,
        frequency: 1,
        nextDueDate,
        assignees: [],
        assignedTo: null,
        assignStrategy: 'no_assignee',
        isRolling: false,
        isActive: true,
        notification: false,
        ...extra,
      }),
    },
    token,
  )

const ids = []
for (const [name, type, due] of [
  ['Daily Truck Inspections/SCBA Inspections', 'daily', at(0, 23, 59)],
  ['Crash Phone Test with ATCT', 'daily', at(-1, 10, 0)],
  ['Wash and Detail Airport 5132', 'weekly', at(0, 23, 59)],
  ['Take out Station Garbages', 'daily', at(0, 21, 0)],
  ['Water Softener Salt Check', 'weekly', at(1, 23, 59)],
  ['5133 MEDBAG Check', 'once', at(3, 23, 59)],
  ['Early AM Perimeter', 'daily', at(-6, 6, 30)],
  ['Old one-off chore', 'once', at(-2, 12, 0)],
]) {
  const r = await chore(name, type, due)
  ids.push(r?.res ?? r?.id ?? r)
}
log('created chores:', JSON.stringify(ids))
// A project with its own task, for the "All Projects" view.
const proj = await api('/projects', { method: 'POST', body: JSON.stringify({ name: 'Monthly Fire Extinguishers', color: '#d32f2f', icon: 'Build' }) }, token)
const projId = proj?.res?.id ?? proj?.id
log('project created:', projId)
if (projId) await chore('Extinguisher Check Hangar', 'weekly', at(2, 23, 59), { projectId: projId })
// Complete one task so the log and "done this shift" have something.
const choresList = await api('/chores/', {}, token)
const first = (choresList.res || []).find(c => c.name.startsWith('Daily Truck'))
if (first) {
  await api(`/chores/${first.id}/do`, { method: 'POST', body: JSON.stringify({ note: 'All good' }) }, token)
}
// Time a task with start -> complete so the log has a duration.
const timed = (choresList.res || []).find(c => c.name.startsWith('Wash and Detail'))
if (timed) {
  await api(`/chores/${timed.id}/start`, { method: 'PUT' }, token)
  await new Promise(r => setTimeout(r, 4000))
  await api(`/chores/${timed.id}/do`, { method: 'POST', body: JSON.stringify({}) }, token)
}

// Undo: complete a task, then undo it straight away.
const undoTarget = (choresList.res || []).find(c => c.name.startsWith('Take out Station'))
if (undoTarget) {
  await api(`/chores/${undoTarget.id}/do`, { method: 'POST', body: JSON.stringify({}) }, token)
  const undo = await api(`/chores/${undoTarget.id}/undo`, { method: 'POST', body: '{}' }, token)
  const after = await api(`/chores/${undoTarget.id}`, {}, token)
  log('UNDO result:', JSON.stringify(undo).slice(0, 120), '| due after undo:', after?.res?.nextDueDate, '| original due:', undoTarget.nextDueDate)
}

// Profile photo upload (1x1 PNG).
{
  const png = Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
    'base64',
  )
  const fd = new FormData()
  fd.append('file', new Blob([png], { type: 'image/png' }), 'photo.PNG')
  const res = await fetch(`${BASE}/api/v1/users/profile_photo`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${token}` },
    body: fd,
  })
  const body = await res.text()
  log('PHOTO upload:', res.status, body.slice(0, 160))
  const sign = (() => {
    try {
      return JSON.parse(body).sign
    } catch {
      return null
    }
  })()
  if (sign) {
    const url = sign.startsWith('http') ? sign : `${BASE}/api/v1/assets/${sign.replace(/^\/+/, '')}`
    const img = await fetch(url)
    log('PHOTO fetch:', img.status, img.headers.get('content-type'), url.replace(/sig=[^&]+/, 'sig=…'))
  }
}

// --- browser ----------------------------------------------------------------
const browser = await chromium.launch()
const context = await browser.newContext({
  viewport: { width: 1440, height: 900 },
  timezoneId: 'America/Chicago',
  locale: 'en-US',
})
const page = await context.newPage()
const consoleErrors = []
page.on('console', m => m.type() === 'error' && consoleErrors.push(m.text()))
page.on('pageerror', e => consoleErrors.push(`pageerror: ${e.message}`))

await page.goto(`${BASE}/login`)
await page.waitForTimeout(1500)
await page.screenshot({ path: `${OUT}/00-login.png` })
fs.writeFileSync(`${OUT}/00-login.txt`, await page.evaluate(() => document.body.innerText))
await page.getByPlaceholder(/username/i).fill(USER.username)
await page.getByPlaceholder(/password/i).fill(USER.password)
await page.getByRole('button', { name: /sign in/i }).click()
await page.waitForURL(u => !u.pathname.startsWith('/login'), { timeout: 20000 }).catch(() => {})
await page.waitForTimeout(2500)
log('after login url:', page.url())

const shot = async (name, path, opts = {}) => {
  if (path) await page.goto(`${BASE}${path}`)
  await page.waitForTimeout(opts.wait ?? 2500)
  if (opts.before) await opts.before().catch(e => log(`  before() failed: ${e.message}`))
  await page.screenshot({ path: `${OUT}/${name}.png`, fullPage: opts.fullPage ?? false })
  const text = await page.evaluate(() => document.body.innerText)
  fs.writeFileSync(`${OUT}/${name}.txt`, `URL: ${page.url()}\n\n${text}`)
  log(`shot ${name}: ${page.url()}`)
}

await shot('01-home', '/home')
await shot('01b-home-quick-add', null, {
  before: async () => {
    await page.getByText(/add a task/i).first().click()
    await page.waitForTimeout(1000)
  },
  wait: 300,
})
await page.keyboard.press('Escape')
await page.waitForTimeout(500)
await shot('02-tasks', '/tasks')
// Old /chores links must land on /tasks.
await page.goto(`${BASE}/chores?project=default`)
await page.waitForTimeout(1500)
log('REDIRECT /chores ->', new URL(page.url()).pathname + new URL(page.url()).search)
// Future repeats on the timeline (on by default, 2 weeks).
await shot('02b-tasks-repeats', '/tasks', { fullPage: true, wait: 3000 })
{
  const t = fs.readFileSync(`${OUT}/02b-tasks-repeats.txt`, 'utf8')
  const n = (t.match(/Daily Truck Inspections/g) || []).length
  log('REPEATS daily truck occurrences on /tasks:', n, n > 3 ? 'OK' : 'TOO FEW')
}
// All Projects overview.
await shot('02c-tasks-all-projects', '/tasks?project=all', { fullPage: true, wait: 3000 })
{
  const t = fs.readFileSync(`${OUT}/02c-tasks-all-projects.txt`, 'utf8')
  log('ALL PROJECTS shows project task:', t.includes('Extinguisher Check Hangar') ? 'OK' : 'MISSING', '| shows default task:', t.includes('Water Softener') ? 'OK' : 'MISSING')
}
await shot('02d-tasks-calendar', null, {
  before: async () => {
    await page.evaluate(() => localStorage.setItem('choreCardViewMode', 'calendar'))
    await page.reload()
    await page.waitForTimeout(2500)
  },
  fullPage: true,
  wait: 300,
})
await page.evaluate(() => localStorage.setItem('choreCardViewMode', 'default'))
await shot('03-create', '/tasks/create', { fullPage: true })
await shot('04-create-custom-repeat', null, {
  before: async () => {
    await page.getByRole('combobox', { name: /schedule type/i }).first().click()
    await page.getByRole('option', { name: /repeating task/i }).click()
    await page.waitForTimeout(600)
    // Show the custom options too (interval / days of week / day of month).
    await page.getByText('Custom', { exact: true }).first().click().catch(() => {})
    await page.waitForTimeout(600)
  },
  fullPage: true,
  wait: 300,
})
await shot('05-quick-add', '/tasks?add_task=1', { wait: 3000 })
await shot('06-task-view', first ? `/tasks/${first.id}` : '/tasks')
await shot('06b-task-menu', null, {
  before: async () => {
    await page.getByRole('button', { name: /^more$/i }).first().click()
    await page.waitForTimeout(600)
  },
  wait: 200,
})
await shot('07-log', '/log')
await shot('07b-log-entry', null, {
  before: async () => {
    await page.locator('tbody tr').filter({ hasText: 'Daily Truck' }).first().click()
    await page.waitForTimeout(700)
  },
  wait: 200,
})
await page.keyboard.press('Escape')
// Shift Info: assign the Captain's phone and the first sleep block, then
// reload to prove the picks were saved on the server.
await shot('07c-shift-info-empty', '/shift', { wait: 2500 })
await shot('07d-shift-info-picker', null, {
  before: async () => {
    await page.getByRole('button', { name: /captain's/i }).first().click()
    await page.waitForTimeout(600)
  },
  wait: 200,
})
try {
  const firstPerson = page.locator('[role=dialog] li [role=button]').filter({ hasNotText: /clear/i }).first()
  const picked = (await firstPerson.locator('.MuiListItemContent-root').innerText()).split('\n')[0].trim()
  await firstPerson.click()
  await page.waitForTimeout(800)
  await page.getByRole('button', { name: /8p/ }).first().click()
  await page.waitForTimeout(600)
  await page.locator('[role=dialog] li [role=button]').filter({ hasNotText: /clear/i }).first().click()
  await page.waitForTimeout(1200)
  await page.reload()
  await page.waitForTimeout(2500)
  const captainBox = (await page.getByRole('button', { name: /captain's/i }).first().textContent()) || ''
  log('SHIFT INFO captain after reload:', JSON.stringify(captainBox), '| expected to contain:', JSON.stringify(picked), picked && captainBox.includes(picked) ? 'OK' : 'MISMATCH')
} catch (e) {
  log('SHIFT INFO flow failed:', e.message)
}
// Put the first crew member on 5181 through the multi-select rig picker.
try {
  await page.goto(`${BASE}/shift`)
  await page.waitForTimeout(2000)
  await page.getByRole('button', { name: /5181 Crash Truck/ }).first().click()
  await page.waitForTimeout(600)
  await page.locator('[role=dialog] li [role=button]').filter({ hasNotText: /done/i }).first().click()
  await page.waitForTimeout(1000)
  await page.screenshot({ path: `${OUT}/07d2-rig-picker.png` })
  await page.getByRole('button', { name: /^done$/i }).first().click()
  await page.waitForTimeout(800)
} catch (e) {
  log('RIG picker flow failed:', e.message)
}
// Day 2 watch time and Day 1 dinner (cooks + description) through the UI.
try {
  await page.goto(`${BASE}/shift`)
  await page.waitForTimeout(2000)
  await page.getByTestId('watch-day-2').getByRole('button', { name: /^1130p/ }).first().click()
  await page.waitForTimeout(600)
  await page.locator('[role=dialog] li [role=button]').filter({ hasNotText: /clear/i }).first().click()
  await page.waitForTimeout(1000)
  await page.getByTestId('dinner-day-1').getByRole('button', { name: /cooking/i }).first().click()
  await page.waitForTimeout(600)
  await page.locator('[role=dialog] li [role=button]').filter({ hasNotText: /done/i }).first().click()
  await page.waitForTimeout(800)
  await page.getByRole('button', { name: /^done$/i }).first().click()
  await page.waitForTimeout(600)
  const note = page.getByLabel('Day 1 dinner description')
  await note.fill('Tacos, rice and beans')
  await note.press('Enter')
  await page.waitForTimeout(1500)
  await page.reload()
  await page.waitForTimeout(2500)
  const watch2 = (await page.getByTestId('watch-day-2').innerText()).replace(/\s+/g, ' ')
  const dinner1 = (await page.getByTestId('dinner-day-1').innerText()).replace(/\s+/g, ' ')
  const noteVal = await page.getByLabel('Day 1 dinner description').inputValue()
  log('WATCH DAY 2 after reload:', watch2, /1130p – 3a → Crew Test/.test(watch2) ? 'OK' : 'CHECK')
  log('DINNER DAY 1 after reload:', dinner1, '| note:', JSON.stringify(noteVal), noteVal === 'Tacos, rice and beans' && /Cooking → (?!Tap to assign)\S/.test(dinner1) ? 'OK' : 'FAIL')
} catch (e) {
  log('WATCH/DINNER flow failed:', e.message)
}
await shot('07e-shift-info-filled', '/shift', { wait: 2500, fullPage: true })
// One phone per person: put the same person on FF1, then Ops; FF1 must empty.
{
  const me = await api('/users/profile', {}, token)
  const uid = me?.res?.id
  if (uid) {
    const T = '2030-01-01'
    await api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: T, slot: 'phone.ff1', userId: uid }) }, token)
    const r = await api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: T, slot: 'phone.ops', userId: uid }) }, token)
    const after = await api(`/crewtak/shift-info?tour=${T}`, {}, token)
    const map = Object.fromEntries((after.res || []).map(x => [x.slot, x.userId]))
    await api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: T, slot: 'sleep.1.0', userId: uid }) }, token)
    await api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: T, slot: 'sleep.1.2', userId: uid }) }, token)
    await api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: T, slot: 'sleep.2.1', userId: uid }) }, token)
    await api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: T, slot: `company.5181.u${uid}`, userId: uid }) }, token)
    await api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: T, slot: `company.5132.u${uid}`, userId: uid }) }, token)
    const wrongUser = await api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: T, slot: `company.5184.u${uid + 999}`, userId: uid }) }, token)
    log('RIG slot/user mismatch rejected:', JSON.stringify(wrongUser).includes('Unknown') ? 'OK' : 'FAIL')
    const after2 = await api(`/crewtak/shift-info?tour=${T}`, {}, token)
    const m2 = Object.fromEntries((after2.res || []).map(x => [x.slot, x.userId]))
    const ok2 = m2['sleep.1.0'] == null && m2['sleep.1.2'] === uid && m2['sleep.2.1'] === uid && m2[`company.5181.u${uid}`] === uid && m2[`company.5132.u${uid}`] === uid && m2['phone.ops'] === uid
    log('WATCH one-per-person, RIGS many-to-many:', JSON.stringify(m2), ok2 ? 'OK' : 'FAIL')
    log('PHONES one-per-person:', JSON.stringify(map), '| cleared:', JSON.stringify(r?.cleared), map['phone.ops'] === uid && map['phone.ff1'] == null ? 'OK' : 'FAIL')
  }
}
// Dinner: many cooks per day, a short description, 255-character limit.
{
  const me = await api('/users/profile', {}, token)
  const uid = me?.res?.id
  const T = '2030-02-01'
  const put = body => api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: T, ...body }) }, token)
  await put({ slot: `dinner.2.u${uid}`, userId: uid })
  await put({ slot: 'dinner.2.note', note: '  Chili night  ' })
  const tooLong = await put({ slot: 'dinner.2.note', note: 'x'.repeat(256) })
  const noteWithUser = await put({ slot: 'dinner.2.note', userId: uid, note: 'x' })
  const got = await api(`/crewtak/shift-info?tour=${T}`, {}, token)
  const rows = Object.fromEntries((got.res || []).map(x => [x.slot, x]))
  const ok = rows[`dinner.2.u${uid}`]?.userId === uid && rows['dinner.2.note']?.note === 'Chili night'
  log('DINNER API:', JSON.stringify(rows['dinner.2.note']), ok ? 'OK' : 'FAIL',
    '| 256 chars rejected:', JSON.stringify(tooLong).includes('255') ? 'OK' : 'FAIL',
    '| note+user rejected:', JSON.stringify(noteWithUser).includes('Unknown') ? 'OK' : 'FAIL')
}
// AWS events: create (door + start/end), validation, list, delete.
const awsIds = {}
{
  const now = Date.now()
  const iso = ms => new Date(ms).toISOString()
  const add = (door, startMs, endMs) =>
    api('/crewtak/aws', { method: 'POST', body: JSON.stringify({ door, startAt: iso(startMs), endAt: iso(endMs) }) }, token)
  const H = 3600 * 1000
  const M = 60 * 1000
  awsIds.running = (await add('bc_east', now - 10 * M, now + 50 * M))?.res?.id
  awsIds.upcoming = (await add('american', now + 2 * H, now + 3 * H))?.res?.id
  // Earlier this shift (rejected if the shift started less than 90 min ago).
  awsIds.done = (await add('delta', now - 90 * M, now - 30 * M))?.res?.id
  awsIds.overlap = (await add('bc_east', now + 2 * H, now + 2 * H + 45 * M))?.res?.id
  // More than 48 hours out is always a later tour: not on the board yet.
  awsIds.later = (await add('allegiant', now + 50 * H, now + 51 * H))?.res?.id
  const toDelete = (await add('salt_room', now + 4 * H, now + 5 * H))?.res?.id
  const badDoor = await add('front_gate', now + H, now + 2 * H)
  const backwards = await add('tsa', now + 2 * H, now + H)
  const tooLong = await add('tsa', now, now + 25 * H)
  const lastShift = await add('tsa', now - 60 * H, now - 59 * H)
  const del = await api(`/crewtak/aws/${toDelete}`, { method: 'DELETE' }, token)
  const delAgain = await api(`/crewtak/aws/${toDelete}`, { method: 'DELETE' }, token)
  const list = (await api('/crewtak/aws', {}, token))?.res || []
  const doors = list.map(e => e.door).join(',')
  const sorted = list.every((e, i) => i === 0 || new Date(list[i - 1].startAt) <= new Date(e.startAt))
  log('AWS created:', JSON.stringify(awsIds), awsIds.running && awsIds.upcoming && awsIds.overlap && awsIds.later ? 'OK' : 'FAIL',
    awsIds.done ? '' : '(done-earlier event rejected: shift started <90 min ago)')
  log('AWS list:', doors, sorted && !doors.includes('salt_room') && doors.includes('allegiant') ? 'OK' : 'FAIL')
  log('AWS rejects bad door:', JSON.stringify(badDoor).includes('door') ? 'OK' : 'FAIL',
    '| end before start:', JSON.stringify(backwards).includes('after') ? 'OK' : 'FAIL',
    '| >24h:', JSON.stringify(tooLong).includes('24') ? 'OK' : 'FAIL',
    '| ended last shift:', JSON.stringify(lastShift).includes('before this shift') ? 'OK' : 'FAIL')
  log('AWS delete:', del?.res === toDelete ? 'OK' : 'FAIL', '| delete again 404:', JSON.stringify(delAgain).includes('gone') ? 'OK' : 'FAIL')
}
// AWS settings: starting doors, earliest/latest window, add / rename / order /
// remove doors (admins only), several events in one Add (all or nothing).
{
  const S = '/crewtak/aws-settings'
  const H = 3600 * 1000
  const iso = ms => new Date(ms).toISOString()
  const now = Date.now()
  const got = await api(S, {}, token)
  const keys = (got?.doors || []).filter(d => !d.removed).map(d => d.key)
  log('AWS SETTINGS LIST:', keys.join(','),
    keys.length === 10 && keys[0] === 'bc_east' && got?.canEditSettings && got?.earliestStart === '' && got?.latestEnd === '' ? 'OK' : 'FAIL')
  const win = await api(S, { method: 'PUT', body: JSON.stringify({ earliestStart: '5:00', latestEnd: '2300' }) }, token)
  const badWin = await api(S, { method: 'PUT', body: JSON.stringify({ earliestStart: '2500', latestEnd: '' }) }, token)
  log('AWS SETTINGS WINDOW:', win?.earliestStart === '0500' && win?.latestEnd === '2300' ? 'OK' : 'FAIL',
    '| bad time rejected:', JSON.stringify(badWin).includes('Earliest') ? 'OK' : 'FAIL')
  const crewTok = (await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokeshift', password: 'shift-pass-1' }) })).access_token
  const crewView = await api(S, {}, crewTok)
  const crewChange = await api(S, { method: 'PUT', body: JSON.stringify({ earliestStart: '0600' }) }, crewTok)
  log('AWS SETTINGS CREW:', crewView?.earliestStart === '0500' && crewView?.canEditSettings === false ? 'OK' : 'FAIL',
    '| crew cannot change:', JSON.stringify(crewChange).includes('Only admins') ? 'OK' : 'FAIL')
  const added = await api(`${S}/doors`, { method: 'POST', body: JSON.stringify({ label: '  Smoke   Cargo Ramp ' }) }, token)
  const newKey = added?.doors?.find(d => d.label === 'Smoke Cargo Ramp')?.key
  const dupe = await api(`${S}/doors`, { method: 'POST', body: JSON.stringify({ label: 'tsa' }) }, token)
  const renamed = await api(`${S}/doors/${newKey}`, { method: 'PUT', body: JSON.stringify({ label: 'Smoke Ramp' }) }, token)
  log('AWS DOORS ADD + RENAME:', newKey, newKey && renamed?.doors?.some(d => d.key === newKey && d.label === 'Smoke Ramp') ? 'OK' : 'FAIL',
    '| duplicate rejected:', JSON.stringify(dupe).includes('already') ? 'OK' : 'FAIL')
  const batch = await api('/crewtak/aws', { method: 'POST', body: JSON.stringify({ events: [
    { door: newKey, startAt: iso(now + 6 * H), endAt: iso(now + 7 * H) },
    { door: 'tsa', startAt: iso(now + 6 * H), endAt: iso(now + 8 * H) },
  ] }) }, token)
  const badBatch = await api('/crewtak/aws', { method: 'POST', body: JSON.stringify({ events: [
    { door: 'tsa', startAt: iso(now + 9 * H), endAt: iso(now + 10 * H) },
    { door: 'front_gate', startAt: iso(now + 9 * H), endAt: iso(now + 10 * H) },
  ] }) }, token)
  const afterBad = (await api('/crewtak/aws', {}, token))?.res || []
  log('AWS BATCH ADD:', Array.isArray(batch?.res) && batch.res.length === 2 ? 'OK' : 'FAIL',
    '| bad row refuses all:', JSON.stringify(badBatch).includes('Row 2') && !afterBad.some(e => Math.abs(new Date(e.startAt) - (now + 9 * H)) < 1000) ? 'OK' : 'FAIL')
  const reversed = [...keys, newKey].reverse()
  const ordered = await api(`${S}/doors/order`, { method: 'POST', body: JSON.stringify({ keys: reversed }) }, token)
  const firstNow = ordered?.doors?.find(d => !d.removed)?.key
  await api(`${S}/doors/order`, { method: 'POST', body: JSON.stringify({ keys: [...keys, newKey] }) }, token)
  log('AWS DOORS ORDER:', firstNow === newKey ? 'OK' : 'FAIL')
  const removed = await api(`${S}/doors/${newKey}`, { method: 'DELETE' }, token)
  const gone = removed?.doors?.find(d => d.key === newKey)
  const onRemoved = await api('/crewtak/aws', { method: 'POST', body: JSON.stringify({ door: newKey, startAt: iso(now + 6 * H), endAt: iso(now + 7 * H) }) }, token)
  const stillListed = ((await api('/crewtak/aws', {}, token))?.res || []).some(e => e.door === newKey)
  log('AWS DOORS REMOVE:', gone?.removed === true && gone?.label === 'Smoke Ramp' ? 'OK' : 'FAIL',
    '| removed door refused for new events:', JSON.stringify(onRemoved).includes('Pick a door') ? 'OK' : 'FAIL',
    '| booked event kept:', stillListed ? 'OK' : 'FAIL')
  for (const e of batch?.res || []) await api(`/crewtak/aws/${e.id}`, { method: 'DELETE' }, token)
  // Back to no limits; the page flow below sets its own.
  await api(S, { method: 'PUT', body: JSON.stringify({ earliestStart: '', latestEnd: '' }) }, token)
}
// Contacts (Resources → Contacts): create, validation, edit, list order, delete.
{
  const add = body => api('/crewtak/contacts', { method: 'POST', body: JSON.stringify(body) }, token)
  const ops = await add({ name: '  Airport   Ops ', phone: '920-555-0142' })
  const pam = await add({ name: 'Pam Sanders', email: ' Pam@Example.COM ' })
  const gone = await add({ name: 'Delete Me', phone: '4567' })
  const noName = await add({ name: ' ', phone: '9205550142' })
  const nothing = await add({ name: 'Ghost' })
  const badEmail = await add({ name: 'Bad', email: 'not-an-email' })
  const badPhone = await add({ name: 'Bad', phone: '12' })
  log('CONTACTS CREATE:', ops?.res?.name === 'Airport Ops' && pam?.res?.email === 'pam@example.com' && gone?.res?.id ? 'OK' : 'FAIL',
    '| no name:', JSON.stringify(noName).includes('name') ? 'OK' : 'FAIL',
    '| no phone/email:', JSON.stringify(nothing).includes('phone number or an email') ? 'OK' : 'FAIL',
    '| bad email:', JSON.stringify(badEmail).includes('email') ? 'OK' : 'FAIL',
    '| short phone:', JSON.stringify(badPhone).includes('too short') ? 'OK' : 'FAIL')
  const edited = await api(`/crewtak/contacts/${pam?.res?.id}`, { method: 'PUT', body: JSON.stringify({ name: 'Pam Sanders', phone: '9205550199', email: 'pam@example.com' }) }, token)
  log('CONTACTS EDIT:', edited?.res?.phone === '9205550199' ? 'OK' : 'FAIL')
  const multi = await add({ name: 'Smoke Multi Phone', email: 'multi@example.gov', phones: [{ number: '920-867-5309', label: 'Cell' }, { number: '19208675310', label: 'Office' }] })
  const badMulti = await add({ name: 'Bad Multi', phones: [{ number: '4567', label: '' }, { number: '', label: 'Office' }] })
  log('CONTACTS SEVERAL PHONES API:', multi?.res?.phones?.length === 2 && multi?.res?.phones?.[1]?.label === 'Office' && multi?.res?.phone === '920-867-5309' ? 'OK' : `FAIL (${JSON.stringify(multi)})`,
    '| description without number:', JSON.stringify(badMulti).includes('Phone 2') ? 'OK' : 'FAIL')
  await api(`/crewtak/contacts/${multi?.res?.id}`, { method: 'DELETE' }, token)
  const del = await api(`/crewtak/contacts/${gone?.res?.id}`, { method: 'DELETE' }, token)
  const delAgain = await api(`/crewtak/contacts/${gone?.res?.id}`, { method: 'DELETE' }, token)
  const list = (await api('/crewtak/contacts', {}, token))?.res || []
  const names = list.map(c => c.name).join(',')
  log('CONTACTS LIST:', names, names === 'Airport Ops,Pam Sanders' ? 'OK' : 'FAIL',
    '| delete:', del?.res === gone?.res?.id ? 'OK' : 'FAIL',
    '| delete again 404:', JSON.stringify(delAgain).includes('gone') ? 'OK' : 'FAIL')
}
// Shopping List (added 1 Dec 2026): item + optional notes, who added it and
// when, anyone on the crew can add / edit / delete, edits keep the adder.
{
  const add = (body, tok = token) => api('/crewtak/shopping', { method: 'POST', body: JSON.stringify(body) }, tok)
  const recent = r => Math.abs(Date.parse(r?.res?.addedAt) - Date.now()) < 5 * 60 * 1000
  const bulb = await add({ item: '  1 or 40 watt   lightbulb ' })
  const rainx = await add({ item: 'Rain-X', notes: 'Gallon' })
  const gone = await add({ item: 'Delete Me' })
  const noItem = await add({ item: '  ', notes: 'only notes' })
  const longNotes = await add({ item: 'Too long', notes: 'n'.repeat(301) })
  log('SHOPPING CREATE:', bulb?.res?.item === '1 or 40 watt lightbulb' && rainx?.res?.notes === 'Gallon' && gone?.res?.id ? 'OK' : 'FAIL',
    '| who added:', ['Crew Test', 'crewtest'].includes(bulb?.res?.addedByName) ? 'OK' : `FAIL (${bulb?.res?.addedByName})`,
    '| date added:', recent(bulb) ? 'OK' : `FAIL (${bulb?.res?.addedAt})`,
    '| no item:', JSON.stringify(noItem).includes('needed') ? 'OK' : 'FAIL',
    '| long notes:', JSON.stringify(longNotes).includes('300') ? 'OK' : 'FAIL')
  // A crew member adds one: it's theirs, and the admin can still edit it.
  const crewTok = (await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokeshift', password: 'shift-pass-1' }) }))?.access_token
  const charger = await add({ item: 'USB-C charger', notes: 'for tablet in 31' }, crewTok)
  log('SHOPPING CREW ADDS:', charger?.res?.id && charger?.res?.addedByName && charger.res.addedByName !== bulb?.res?.addedByName ? 'OK' : `FAIL (${JSON.stringify(charger)})`)
  const edited = await api(`/crewtak/shopping/${rainx?.res?.id}`, { method: 'PUT', body: JSON.stringify({ item: 'Rain-X - Gallon', notes: '' }) }, crewTok)
  log('SHOPPING EDIT:', edited?.res?.item === 'Rain-X - Gallon' && edited?.res?.notes === '' ? 'OK' : 'FAIL',
    '| keeps who/when added:', edited?.res?.addedBy === rainx?.res?.addedBy && Date.parse(edited?.res?.addedAt) === Date.parse(rainx?.res?.addedAt) ? 'OK' : 'FAIL')
  const del = await api(`/crewtak/shopping/${gone?.res?.id}`, { method: 'DELETE' }, crewTok)
  const delAgain = await api(`/crewtak/shopping/${gone?.res?.id}`, { method: 'DELETE' }, token)
  const list = (await api('/crewtak/shopping', {}, token))?.res || []
  const items = list.map(i => i.item).join(',')
  log('SHOPPING LIST:', items, items === '1 or 40 watt lightbulb,Rain-X - Gallon,USB-C charger' ? 'OK' : 'FAIL',
    '| delete:', del?.res === gone?.res?.id ? 'OK' : 'FAIL',
    '| delete again 404:', JSON.stringify(delAgain).includes('gone') ? 'OK' : 'FAIL')
}
// Resources → Policies / Union Docs (added 28 Nov 2026): upload, list, open,
// replace (history kept), crew members view only, bad files refused, delete.
const SMOKE_PDF = (text) => new Blob([`%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj 2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj 3 0 obj<</Type/Page/MediaBox[0 0 612 792]/Parent 2 0 R>>endobj\n% ${text}\ntrailer<</Root 1 0 R>>\n%%EOF\n`], { type: 'application/pdf' })
const docUpload = async (path, fields, file, name, tok = token) => {
  const form = new FormData()
  for (const [k, v] of Object.entries(fields || {})) form.append(k, v)
  if (file) form.append('file', file, name)
  const res = await fetch(`${BASE}/api/v1${path}`, { method: 'POST', body: form, headers: tok ? { Authorization: `Bearer ${tok}` } : {} })
  let body = {}
  try { body = await res.json() } catch {}
  return { status: res.status, body }
}
{
  const sog = await docUpload('/crewtak/documents', { category: 'policies', title: ' SOG  A22 ', notes: 'Holdovers' }, SMOKE_PDF('sog a22 v1'), 'SOG_A22.pdf')
  const sog3 = await docUpload('/crewtak/documents', { category: 'policies', title: 'SOG A3' }, SMOKE_PDF('sog a3'), 'a3.pdf')
  // Union Docs (IAFF Union module since 26 Dec 2026): union members only, so
  // the smoke admin is refused and a manager who's a member uploads.
  const uMgr = await api('/users/subaccounts', { method: 'POST', body: JSON.stringify({ childName: 'smokeunionmgr', password: 'union-pass-1', role: 'manager', unionMember: true }) }, token)
  const uTok = (await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokeunionmgr', password: 'union-pass-1' }) }))?.access_token
  const adminCba = await docUpload('/crewtak/documents', { category: 'union' }, SMOKE_PDF('cba'), 'CBA.pdf')
  const adminUnion = await fetch(`${BASE}/api/v1/crewtak/documents?category=union`, { headers: { Authorization: `Bearer ${token}` } })
  log('UNION DOCS MEMBERS ONLY:', adminCba.status === 403 && adminUnion.status === 403 ? 'OK' : `FAIL (${adminCba.status} ${adminUnion.status})`)
  const cba = await docUpload('/crewtak/documents', { category: 'union' }, SMOKE_PDF('cba'), 'Local_1234 CBA 2026.pdf', uTok)
  await api(`/users/subaccounts/${uMgr?.res?.id}`, { method: 'DELETE' }, token)
  const gone = await docUpload('/crewtak/documents', { category: 'policies', title: 'Delete Me' }, SMOKE_PDF('x'), 'x.pdf')
  log('DOCUMENTS UPLOAD:', sog.status === 200 && sog.body?.res?.title === 'SOG A22' && sog3.status === 200 ? 'OK' : `FAIL (${sog.status} ${JSON.stringify(sog.body).slice(0, 160)})`,
    '| title from file name:', cba.body?.res?.title === 'Local 1234 CBA 2026' ? 'OK' : `FAIL (${cba.body?.res?.title})`)
  const badType = await docUpload('/crewtak/documents', { category: 'policies', title: 'x' }, new Blob(['hello']), 'notes.txt')
  const fakePdf = await docUpload('/crewtak/documents', { category: 'policies', title: 'x' }, new Blob(['<html><script>alert(1)</script>']), 'fake.pdf')
  const noFile = await docUpload('/crewtak/documents', { category: 'policies', title: 'x' })
  log('DOCUMENTS BAD FILES:', badType.status === 400 && fakePdf.status === 400 && noFile.status === 400 ? 'OK' : `FAIL (${badType.status} ${fakePdf.status} ${noFile.status})`)
  const replaced = await docUpload(`/crewtak/documents/${sog.body?.res?.id}/versions`, {}, SMOKE_PDF('sog a22 v2'), 'SOG A22 rev 2026.pdf')
  log('DOCUMENTS REPLACE:', replaced.body?.res?.versions?.length === 2 && replaced.body?.res?.current?.version === 2 ? 'OK' : `FAIL (${JSON.stringify(replaced.body).slice(0, 200)})`)
  const renamed = await api(`/crewtak/documents/${sog.body?.res?.id}`, { method: 'PUT', body: JSON.stringify({ title: 'SOG A22 Holdovers', notes: 'Under 4 h = Hold' }) }, token)
  log('DOCUMENTS RENAME:', renamed?.res?.title === 'SOG A22 Holdovers' ? 'OK' : 'FAIL')
  const del = await api(`/crewtak/documents/${gone.body?.res?.id}`, { method: 'DELETE' }, token)
  const list = await api('/crewtak/documents?category=policies', {}, token)
  const titles = (list?.res || []).map(d => d.title).join(',')
  log('DOCUMENTS LIST:', titles, titles === 'SOG A3,SOG A22 Holdovers' && list?.canManage === true ? 'OK' : 'FAIL',
    '| delete:', del?.res === gone.body?.res?.id ? 'OK' : 'FAIL')
  // Open the current and the old file through their signed links.
  const doc = (list?.res || []).find(d => d.title === 'SOG A22 Holdovers')
  const open = await fetch(`${BASE}/api/v1${doc?.current?.url}`)
  const openText = await open.text()
  const old = await fetch(`${BASE}/api/v1${doc?.versions?.[1]?.url}`).then(r => r.text()).catch(() => '')
  const dl = await fetch(`${BASE}/api/v1${doc?.current?.downloadUrl}`)
  const tampered = await fetch(`${BASE}/api/v1${(doc?.current?.url || '').replace('sig=', 'sig=0')}`)
  log('DOCUMENTS OPEN:', open.status === 200 && open.headers.get('content-type') === 'application/pdf' && /inline/.test(open.headers.get('content-disposition') || '') && openText.includes('sog a22 v2') ? 'OK' : `FAIL (${open.status} ${open.headers.get('content-type')})`,
    '| old version:', old.includes('sog a22 v1') ? 'OK' : 'FAIL',
    '| download:', /attachment/.test(dl.headers.get('content-disposition') || '') ? 'OK' : 'FAIL',
    '| tampered link 403:', tampered.status === 403 ? 'OK' : `FAIL (${tampered.status})`)
  // A crew member (role Crew) can view but not change anything.
  const crewLogin = await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokeshift', password: 'shift-pass-1' }) })
  const crewToken = crewLogin?.access_token || crewLogin?.token
  if (crewToken) {
    const crewList = await api('/crewtak/documents?category=union', {}, crewToken)
    const crewUp = await docUpload('/crewtak/documents', { category: 'union', title: 'x' }, SMOKE_PDF('x'), 'x.pdf', crewToken)
    const crewDel = await fetch(`${BASE}/api/v1/crewtak/documents/${cba.body?.res?.id}`, { method: 'DELETE', headers: { Authorization: `Bearer ${crewToken}` } })
    log('DOCUMENTS CREW VIEW ONLY:', crewList?.res?.length === 1 && crewList?.canManage === false && crewUp.status === 403 && crewDel.status === 403 ? 'OK' : `FAIL (${crewList?.res?.length} ${crewList?.canManage} ${crewUp.status} ${crewDel.status})`)
  } else {
    log('DOCUMENTS CREW VIEW ONLY: FAIL (crew login failed)')
  }
}
// Regulated Garbage (added 26 Dec 2026): add, file, done / undo, checks,
// settings admins only. One arrival is left for the page and board checks.
const garbageIds = {}
{
  const H = 3600 * 1000
  const iso = ms => new Date(Date.now() + ms).toISOString()
  const add = events => api('/crewtak/garbage', { method: 'POST', body: JSON.stringify({ events }) }, token)
  const crewTok = (await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokeshift', password: 'shift-pass-1' }) })).access_token
  const made = await add([
    { arrivalAt: iso(0), origin: ' Munich,  Germany ', note: 'Two bags' },
    { arrivalAt: iso(50 * H), origin: 'GDL' },
    { arrivalAt: iso(60 * 1000), origin: 'Delete Me' },
  ])
  ;[garbageIds.now, garbageIds.later, garbageIds.gone] = made?.ids || []
  const bad = await add([{ arrivalAt: iso(0), origin: 'OK' }, { arrivalAt: iso(0), origin: '' }])
  const old = await add([{ arrivalAt: iso(-60 * H), origin: 'Old' }])
  const list = await api('/crewtak/garbage', {}, crewTok)
  const first = (list?.res || []).find(a => a.id === garbageIds.now)
  log('GARBAGE ADD + LIST:', first?.origin === 'Munich, Germany' && list?.res?.length === 3 && list?.doneAfterHours === 4 ? 'OK' : `FAIL (${JSON.stringify(list).slice(0, 200)})`,
    '| bad row refused:', /^Row 2/.test(JSON.parse(JSON.stringify(bad))?.error || '') ? 'OK' : 'FAIL',
    '| last shift refused:', /before this shift/.test(old?.error || '') ? 'OK' : 'FAIL')
  const wrongType = await docUpload(`/crewtak/garbage/${garbageIds.now}/file`, {}, new Blob(['Subject: x']), 'email.eml')
  const up = await docUpload(`/crewtak/garbage/${garbageIds.now}/file`, {}, SMOKE_PDF('garbage email'), 'Garbage notice.pdf', crewTok)
  const file = (up.body?.res || []).find(a => a.id === garbageIds.now)?.file
  const open = await fetch(`${BASE}/api/v1${file?.url}`)
  const openText = await open.text()
  const tampered = await fetch(`${BASE}/api/v1${(file?.url || '').replace('sig=', 'sig=0')}`)
  log('GARBAGE FILE:', open.status === 200 && openText.includes('garbage email') && /inline/.test(open.headers.get('content-disposition') || '') ? 'OK' : `FAIL (${up.status} ${open.status})`,
    '| email file refused:', wrongType.status === 400 ? 'OK' : `FAIL (${wrongType.status})`,
    '| tampered link 403:', tampered.status === 403 ? 'OK' : `FAIL (${tampered.status})`)
  const done = await api(`/crewtak/garbage/${garbageIds.now}/done`, { method: 'POST', body: '{"done":true}' }, crewTok)
  const undone = await api(`/crewtak/garbage/${garbageIds.now}/done`, { method: 'POST', body: '{"done":false}' }, crewTok)
  const pick = b => (b?.res || []).find(a => a.id === garbageIds.now)
  const del = await api(`/crewtak/garbage/${garbageIds.gone}`, { method: 'DELETE' }, crewTok)
  log('GARBAGE DONE + UNDO:', pick(done)?.tapped === true && pick(done)?.doneByName === 'Smoke Shift' && pick(undone)?.tapped === false ? 'OK' : 'FAIL',
    '| delete:', del?.res?.length === 2 ? 'OK' : 'FAIL')
  const crewSet = await api('/crewtak/garbage-settings', { method: 'PUT', body: '{"doneAfterHours":6}' }, crewTok)
  const set = await api('/crewtak/garbage-settings', { method: 'PUT', body: '{"doneAfterHours":6}' }, token)
  await api('/crewtak/garbage-settings', { method: 'PUT', body: '{"doneAfterHours":4}' }, token)
  log('GARBAGE SETTINGS:', set?.doneAfterHours === 6 && /Only admins/.test(crewSet?.error || '') ? 'OK' : 'FAIL')
}
// Fire Extinguishers (added 26 Dec 2026): areas by shift, crossed off by hand.
const extOpen = {}
{
  const crewTok = (await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokeshift', password: 'shift-pass-1' }) })).access_token
  const E = '/crewtak/extinguishers'
  const start = await api(E, {}, crewTok)
  const month = start?.month
  for (const s of ['A', 'B', 'C']) extOpen[s] = (start?.res || []).filter(a => a.shift === s).map(a => a.name)
  log('EXTINGUISHERS LIST:', start?.res?.length === 18 && extOpen.A.length === 10 && extOpen.B.length === 3 && extOpen.C.length === 5 && start.res.every(a => !a.check) ? 'OK' : `FAIL (${JSON.stringify(start).slice(0, 200)})`)
  const put = (key, b, tok = crewTok) => api(`${E}/${key}`, { method: 'PUT', body: JSON.stringify({ month, ...b }) }, tok)
  const pick = (b, k) => (b?.res || []).find(a => a.key === k)?.check
  const done = pick(await put('sre', { done: true }), 'sre')
  const flagged = pick(await put('sre', { done: true, issue: true, note: 'Gauge in red' }, token), 'sre')
  const noNote = await put('sre', { done: true, issue: true })
  const undone = pick(await put('sre', { done: false }), 'sre')
  const old = await put('sre', { done: true, month: '2020-01' })
  log('EXTINGUISHERS CHECK + ISSUE + UNDO:', done?.by === 'Smoke Shift' && done?.source === 'hand' && flagged?.by === 'Smoke Shift' && flagged?.issue && flagged?.note === 'Gauge in red' && !undone ? 'OK' : `FAIL (${JSON.stringify([done, flagged, undone])})`,
    '| issue needs a note:', /what's wrong/.test(noNote?.error || '') ? 'OK' : 'FAIL',
    '| other month refused:', /this month/.test(old?.error || '') ? 'OK' : 'FAIL')
}
// Settings → API Keys (added 26 Dec 2026): admins only, key never sent back.
{
  const crewTok = (await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokeshift', password: 'shift-pass-1' }) })).access_token
  const body = JSON.stringify({ domain: 'api.example.com', key: 'smoke_key_abcdef123456', note: 'Radar' })
  const crewGet = await api('/crewtak/api-keys', {}, crewTok)
  const crewAdd = await api('/crewtak/api-keys', { method: 'POST', body }, crewTok)
  const made = await api('/crewtak/api-keys', { method: 'POST', body }, token)
  log('API KEYS:', made?.res?.[0]?.ending === '3456' && !JSON.stringify(made).includes('smoke_key') ? 'OK' : `FAIL (${JSON.stringify(made).slice(0, 200)})`,
    '| crew refused:', /Only admins/.test(crewGet?.error || '') && /Only admins/.test(crewAdd?.error || '') ? 'OK' : 'FAIL')
  // Test button: made-up keys, so each service should refuse them.
  for (const domain of ['511wi.gov', 'app.emergencynetworking.com']) {
    const list = await api('/crewtak/api-keys', { method: 'POST', body: JSON.stringify({ domain, key: 'smokeNotARealKey0000' }) }, token)
    const row = (list?.res || []).find(k => k.domain === domain)
    const crewTest = await api(`/crewtak/api-keys/${row?.id}/test`, { method: 'POST' }, crewTok)
    const tested = await api(`/crewtak/api-keys/${row?.id}/test`, { method: 'POST' }, token)
    await api(`/crewtak/api-keys/${row?.id}`, { method: 'DELETE' }, token)
    log(`API KEY TEST ${domain}:`, row?.testable && tested?.res?.ok === false && /didn't accept/.test(tested.res.message) ? 'OK' : 'FAIL', JSON.stringify(tested),
      '| crew refused:', /Only admins/.test(crewTest?.error || '') ? 'OK' : 'FAIL')
  }
}
// Shift History (added 26 Dec 2026): assignments on an old shift get filled in
// by the server within a minute or so; checked further down.
const historyTour = '2026-11-07'
{
  const uid = (await api('/users/profile', {}, token))?.res?.id
  const put = (slot, extra = { userId: uid }) => api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: historyTour, slot, ...extra }) }, token)
  for (const slot of ['phone.captain', 'sleep.1.2', 'sleep.2.0', 'officer', `company.5181.u${uid}`, `dinner.1.u${uid}`]) await put(slot)
  await put('dinner.1.note', { userId: null, note: 'Chili' })
}
// Resources → Module Settings (added 2 Dec 2026): blocks from the server,
// Crash Charts (PDFs + pictures), per-block view / manage / hide, add,
// reorder, delete. Admins + managers only.
{
  const rawStatus = async (path, opts = {}, tok) => {
    const res = await fetch(`${BASE}/api/v1${path}`, {
      ...opts,
      headers: { 'Content-Type': 'application/json', ...(tok ? { Authorization: `Bearer ${tok}` } : {}) },
    })
    return res.status
  }
  const blocks = await api('/crewtak/resource-blocks', {}, token)
  const keys = (blocks?.res || []).map(b => b.key).join(',')
  const crashBlock = (blocks?.res || []).find(b => b.key === 'crash-charts')
  log('RESOURCE BLOCKS LIST:', keys, keys === 'contacts,policies,crash-charts' && blocks?.canEditSettings === true ? 'OK' : 'FAIL',
    '| crash charts types:', (crashBlock?.fileTypes || []).join(',') === 'pdf,image' ? 'OK' : `FAIL (${JSON.stringify(crashBlock)})`)
  const PNG = new Blob([new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4])], { type: 'image/png' })
  const chart = await docUpload('/crewtak/documents', { category: 'crash-charts' }, PNG, 'Boeing_737-800.png')
  const chartPdf = await docUpload('/crewtak/documents', { category: 'crash-charts', title: 'Airbus A320' }, SMOKE_PDF('a320'), 'a320.pdf')
  const word = await docUpload('/crewtak/documents', { category: 'crash-charts', title: 'x' }, new Blob(['PK\x03\x04 not really']), 'charts.docx')
  log('CRASH CHARTS UPLOAD:', chart.status === 200 && chart.body?.res?.title === 'Boeing 737-800' && chartPdf.status === 200 ? 'OK' : `FAIL (${chart.status} ${JSON.stringify(chart.body).slice(0, 160)} ${chartPdf.status})`,
    '| word refused:', word.status === 400 && /Only PDF and image/.test(word.body?.error || '') ? 'OK' : `FAIL (${word.status} ${JSON.stringify(word.body)})`)
  const crewTok = (await api('/auth/login', { method: 'POST', body: JSON.stringify({ username: 'smokeshift', password: 'shift-pass-1' }) }))?.access_token
  const putBlock = (key, body, tok = token) => api(`/crewtak/resource-blocks/${key}`, { method: 'PUT', body: JSON.stringify(body) }, tok)
  const crewBlocks = await api('/crewtak/resource-blocks', {}, crewTok)
  const crewMake = await rawStatus('/crewtak/resource-blocks', { method: 'POST', body: JSON.stringify({ title: 'Nope', icon: 'folder', viewAccess: 'everyone', manageAccess: 'everyone', fileTypes: ['pdf'] }) }, crewTok)
  const crewChartUp = await docUpload('/crewtak/documents', { category: 'crash-charts', title: 'x' }, SMOKE_PDF('x'), 'x.pdf', crewTok)
  log('RESOURCE BLOCKS CREW:', crewBlocks?.canEditSettings === false && crewMake === 403 && crewChartUp.status === 403 ? 'OK' : `FAIL (${crewBlocks?.canEditSettings} ${crewMake} ${crewChartUp.status})`)
  // A managers-only block: crew can't see or open it.
  const made = await api('/crewtak/resource-blocks', { method: 'POST', body: JSON.stringify({ title: 'Pre-Plans', icon: 'map', viewAccess: 'managers', manageAccess: 'managers', fileTypes: ['pdf'] }) }, token)
  const crewKeys = ((await api('/crewtak/resource-blocks', {}, crewTok))?.res || []).map(b => b.key).join(',')
  const crewOpen = await rawStatus('/crewtak/documents?category=pre-plans', {}, crewTok)
  const wider = await rawStatus('/crewtak/resource-blocks', { method: 'POST', body: JSON.stringify({ title: 'Oops', icon: 'map', viewAccess: 'admins', manageAccess: 'everyone', fileTypes: ['pdf'] }) }, token)
  log('RESOURCE BLOCKS ADD + VIEW ACCESS:', made?.res?.key === 'pre-plans' && !crewKeys.includes('pre-plans') && crewOpen === 403 && wider === 400 ? 'OK' : `FAIL (${JSON.stringify(made).slice(0, 120)} ${crewKeys} ${crewOpen} ${wider})`)
  // Hide Policies from the crew, then show it again.
  const uni = (blocks?.res || []).find(b => b.key === 'policies')
  const uniBody = { title: uni?.title, blurb: uni?.blurb, icon: uni?.icon, viewAccess: 'everyone', manageAccess: 'managers', fileTypes: uni?.fileTypes }
  await putBlock('policies', { ...uniBody, hidden: true })
  const crewHidden = ((await api('/crewtak/resource-blocks', {}, crewTok))?.res || []).map(b => b.key).join(',')
  const crewUnion = await rawStatus('/crewtak/documents?category=policies', {}, crewTok)
  await putBlock('policies', { ...uniBody, hidden: false })
  log('RESOURCE BLOCKS HIDE:', !crewHidden.includes('policies') && crewUnion === 403 ? 'OK' : `FAIL (${crewHidden} ${crewUnion})`)
  // Contacts: managers-only changes; crew still see it.
  await putBlock('contacts', { title: 'Contacts', blurb: 'Phone book: names, phone numbers and emails', icon: 'contacts', viewAccess: 'everyone', manageAccess: 'managers' })
  const crewContact = await rawStatus('/crewtak/contacts', { method: 'POST', body: JSON.stringify({ name: 'Nope', phone: '9205550100' }) }, crewTok)
  const crewContacts = await api('/crewtak/contacts', {}, crewTok)
  await putBlock('contacts', { title: 'Contacts', blurb: 'Phone book: names, phone numbers and emails', icon: 'contacts', viewAccess: 'everyone', manageAccess: 'everyone' })
  log('RESOURCE BLOCKS CONTACTS ACCESS:', crewContact === 403 && crewContacts?.canManage === false && (crewContacts?.res || []).length === 2 ? 'OK' : `FAIL (${crewContact} ${crewContacts?.canManage})`)
  // Reorder and put back; built-in blocks can't be deleted; the empty added one can.
  const order = await api('/crewtak/resource-blocks/order', { method: 'POST', body: JSON.stringify({ keys: ['pre-plans', 'contacts', 'policies', 'crash-charts'] }) }, token)
  const reordered = ((await api('/crewtak/resource-blocks', {}, token))?.res || []).map(b => b.key).join(',')
  await api('/crewtak/resource-blocks/order', { method: 'POST', body: JSON.stringify({ keys: ['contacts', 'policies', 'crash-charts', 'pre-plans'] }) }, token)
  const delBuiltin = await rawStatus('/crewtak/resource-blocks/policies', { method: 'DELETE' }, token)
  const delMade = await api('/crewtak/resource-blocks/pre-plans', { method: 'DELETE' }, token)
  const after = ((await api('/crewtak/resource-blocks', {}, token))?.res || []).map(b => b.key).join(',')
  log('RESOURCE BLOCKS ORDER + DELETE:', order?.res && reordered.startsWith('pre-plans,contacts') && delBuiltin === 400 && delMade?.res === 'pre-plans' && after === 'contacts,policies,crash-charts' ? 'OK' : `FAIL (${reordered} ${delBuiltin} ${JSON.stringify(delMade)} ${after})`)
  // Passwords & PINs blocks (added 2 Dec 2026): the type is picked when the
  // block is added; the list never carries the passwords; showing one is
  // logged; only one phone book; a block must be empty to delete.
  const pw = await api('/crewtak/resource-blocks', { method: 'POST', body: JSON.stringify({ kind: 'passwords', title: 'Passwords & PINs', icon: 'lock', viewAccess: 'everyone', manageAccess: 'everyone' }) }, token)
  const pwKey = pw?.res?.key
  const addSecret = (body, tok = token) => api('/crewtak/secrets', { method: 'POST', body: JSON.stringify({ block: pwKey, ...body }) }, tok)
  const gate = await addSecret({ title: 'Gate 3 keypad', secret: '8675', notes: 'by hangar 3' })
  const wifi = await addSecret({ title: 'Station Wi-Fi', username: 'crew', secret: 'hunter2 pass' }, crewTok)
  const rawList = await fetch(`${BASE}/api/v1/crewtak/secrets?block=${pwKey}`, { headers: { Authorization: `Bearer ${crewTok}` } }).then(r => r.text()).catch(() => '')
  let pwList = {}
  try { pwList = JSON.parse(rawList) } catch {}
  log('PASSWORDS ADD + LIST:', pwKey === 'passwords-pins' && pw?.res?.kind === 'passwords' && gate?.res?.id && wifi?.res?.id && (pwList.res || []).length === 2 && pwList.canManage === true ? 'OK' : `FAIL (${pwKey} ${JSON.stringify(pwList).slice(0, 200)})`,
    '| no passwords in list:', !/8675|hunter2|v1:/.test(rawList) && !/8675/.test(JSON.stringify(gate)) ? 'OK' : 'FAIL')
  const rev = await api(`/crewtak/secrets/${gate?.res?.id}/reveal`, { method: 'POST' }, crewTok)
  const views = await api(`/crewtak/secrets/views?block=${pwKey}`, {}, token)
  const crewViews = await rawStatus(`/crewtak/secrets/views?block=${pwKey}`, {}, crewTok)
  log('PASSWORDS REVEAL + LOG:', rev?.res?.secret === '8675' && (views?.res || []).length === 1 && views.res[0].title === 'Gate 3 keypad' && crewViews === 403 ? 'OK' : `FAIL (${JSON.stringify(rev)} ${JSON.stringify(views).slice(0, 160)} ${crewViews})`)
  const secondBook = await rawStatus('/crewtak/resource-blocks', { method: 'POST', body: JSON.stringify({ kind: 'contacts', title: 'Vendors', icon: 'contacts', viewAccess: 'everyone', manageAccess: 'everyone' }) }, token)
  const delFull = await rawStatus(`/crewtak/resource-blocks/${pwKey}`, { method: 'DELETE' }, token)
  log('RESOURCE BLOCK TYPES:', secondBook === 400 && delFull === 400 ? 'OK' : `FAIL (${secondBook} ${delFull})`)
}
// Server-side METAR.
{
  const m = await api('/crewtak/weather/metar', {}, token)
  log('METAR API:', JSON.stringify(m).slice(0, 220), /^(SPECI )?KATW /.test(m?.res?.raw || '') ? 'OK' : 'FAIL')
}
const badSlot = await api('/crewtak/shift-info', { method: 'PUT', body: JSON.stringify({ tour: '2026-01-01', slot: 'nope', userId: null }) }, token)
log('SHIFT INFO bad slot rejected:', JSON.stringify(badSlot).slice(0, 80))
// Clear all overdue from Home.
{
  const before = (await api('/chores/', {}, token)).res || []
  const overdueBefore = before.filter(c => c.nextDueDate && new Date(c.nextDueDate) < new Date())
  log('CLEAR OVERDUE before:', overdueBefore.map(c => c.name).join(' | '))
  await page.setViewportSize({ width: 1440, height: 900 })
  await shot('18-home-clear-button', '/home', { wait: 2500 })
  try {
    await page.getByRole('button', { name: /clear all overdue tasks/i }).first().click()
    await page.waitForTimeout(700)
    await page.screenshot({ path: `${OUT}/18b-clear-confirm.png` })
    await page.getByRole('button', { name: /skip them all/i }).first().click()
    await page.waitForTimeout(3000)
    await page.screenshot({ path: `${OUT}/18c-home-after-clear.png` })
  } catch (e) {
    log('CLEAR OVERDUE UI failed:', e.message)
  }
  const after = (await api('/chores/', {}, token)).res || []
  const overdueAfter = after.filter(c => c.nextDueDate && new Date(c.nextDueDate) < new Date())
  const perim = after.find(c => c.name === 'Early AM Perimeter')
  log('CLEAR OVERDUE after:', overdueAfter.length === 0 ? 'none OK' : overdueAfter.map(c => c.name).join(' | '), '| perimeter next due:', perim?.nextDueDate, '| one-off still active:', Boolean(after.find(c => c.name === 'Old one-off chore')))
  if (perim) {
    const h = await api(`/chores/${perim.id}/history`, {}, token)
    const rows = (h.res || []).map(x => `status=${x.status} by=${x.completedBy}`)
    log('CLEAR OVERDUE perimeter history:', rows.join(', '))
  }
}
await shot('08-settings', '/settings', { fullPage: true })
// Crew Settings was merged into Crew Users; the old address forwards there.
await shot('08b-crew-settings-redirect', '/settings/circle')
log('CREW SETTINGS REDIRECT:', page.url().endsWith('/settings/subaccounts') ? 'OK' : `FAIL (${page.url()})`)
await shot('08c-profile', '/settings/profile', { fullPage: true })
await shot('08d-crew-users', '/settings/subaccounts', { fullPage: true })
{
  const rankBoxes = await page.getByTestId('crew-rank').count()
  const qualGroups = await page.getByTestId('crew-quals').count()
  const hireBoxes = await page.getByTestId('crew-hire-date').count()
  log('CREW USERS RANK / QUALS / HIRE DATE:', rankBoxes > 0 && qualGroups === rankBoxes && hireBoxes === rankBoxes ? 'OK' : `FAIL (${rankBoxes} ${qualGroups} ${hireBoxes})`)
}
await shot('08e-crew-users-add', null, {
  before: async () => {
    await page.getByRole('button', { name: /^add user$/i }).first().click()
    await page.waitForTimeout(800)
    await page.getByRole('combobox', { name: 'Role' }).click()
    await page.waitForTimeout(500)
  },
})
await page.keyboard.press('Escape').catch(() => {})
await page.keyboard.press('Escape').catch(() => {})
await shot('09-activities', '/activities', { fullPage: true })
await shot('10-hidden-route-points', '/points')
await shot('11-hidden-route-things', '/things')
await shot('11b-training', '/training')
// Work-in-progress modules (added 21 Nov 2026).
await shot('11c-schedule', '/schedule')
{
  const rows = await page.getByTestId('seniority-row').count()
  const first = await page.getByTestId('seniority-row').first().innerText().catch(() => '')
  log('SCHEDULE SENIORITY LIST:', rows >= 2 && /Smoke Rank/.test(first) ? 'OK' : `FAIL (${rows} rows, first: ${JSON.stringify(first)})`)
}
// Force list on /schedule (added 28 Nov 2026): three A/B/C people, least OT
// first, the next-up box, and the test-data banner after loading test data.
{
  const rows = await page.getByTestId('force-row').count()
  const first = await page.getByTestId('force-row').first().innerText().catch(() => '')
  const next = await page.getByTestId('force-next-name').innerText().catch(() => '')
  log('SCHEDULE FORCE LIST:', rows === 3 && /Smoke Shift/.test(first) && /Next forced: Smoke/.test(next) ? 'OK' : `FAIL (${rows} rows, first: ${JSON.stringify(first)}, next: ${JSON.stringify(next)})`)
  try {
    await page.getByRole('button', { name: /^load test data$/i }).click()
    await page.waitForTimeout(1500)
    const banner = await page.getByTestId('force-test-banner').innerText().catch(() => '')
    log('SCHEDULE FORCE LIST TEST DATA:', /Test numbers/.test(banner) ? 'OK' : `FAIL (${JSON.stringify(banner)})`)
    await page.getByTestId('ot-log-toggle').click()
    await page.waitForTimeout(800)
    await shot('11c2-schedule-test-data', null, { fullPage: true, wait: 300 })
    const logRows = await page.getByTestId('ot-row').count()
    await page.getByRole('button', { name: /^clear test data$/i }).click()
    await page.waitForTimeout(1500)
    const left = await page.getByTestId('ot-row').count()
    log('SCHEDULE OT LOG:', logRows > 3 && left === 3 ? 'OK' : `FAIL (${logRows} with test data, ${left} after clearing)`)
    await page.getByRole('button', { name: /^log ot$/i }).click()
    await page.waitForTimeout(600)
    await page.getByRole('combobox', { name: 'Kind' }).click()
    await page.getByRole('option', { name: /holdover/i }).click()
    await page.getByLabel('Hours').fill('3.5')
    const asText = await page.getByTestId('ot-holdover-as').innerText().catch(() => '')
    log('SCHEDULE LOG OT HOLDOVER PREVIEW:', /Hold\b/.test(asText) && !/OT Forced/.test(asText.split('(')[0]) ? 'OK' : `FAIL (${JSON.stringify(asText)})`)
    await shot('11c3-schedule-log-ot', null, { wait: 300 })
    await page.getByRole('button', { name: /^cancel$/i }).click().catch(() => {})
    await page.getByTestId('top-log-toggle').click()
    await page.waitForTimeout(800)
    const topRows = await page.getByTestId('top-row').count()
    const topFirst = await page.getByTestId('top-row').first().innerText().catch(() => '')
    const emailSwitch = await page.getByTestId('top-email').innerText().catch(() => '')
    log('SCHEDULE #1 LOG:', topRows >= 1 && /#1 Smoke Shift/.test(topFirst) ? 'OK' : `FAIL (${topRows} rows, first: ${JSON.stringify(topFirst)})`,
      '| email switch (off):', /Email the new #1/.test(emailSwitch) && /Off: nobody is emailed/.test(emailSwitch) ? 'OK' : `FAIL (${JSON.stringify(emailSwitch)})`)
    await shot('11c4-schedule-top-log', null, { fullPage: true, wait: 300 })
  } catch (e) {
    log('SCHEDULE FORCE LIST UI flow failed:', e.message)
  }
}
// Live Map traffic cameras (added 26 Dec 2026). CI has no 511WI key, so the
// page says so; then a made-up camera list checks the pins, list and dialog.
{
  const res = await api('/crewtak/roads/cameras', {}, token)
  log('CAMERAS API WITHOUT KEY:', res?.configured === false && Array.isArray(res?.res) ? 'OK' : `FAIL (${JSON.stringify(res)})`)
  const anon = await fetch(`${BASE}/api/v1/crewtak/roads/cameras`)
  log('CAMERAS API NEEDS LOGIN:', anon.status === 401 ? 'OK' : `FAIL (${anon.status})`)
  await shot('11d-live-map', '/map')
  const note = await page.getByTestId('camera-note').innerText().catch(() => '')
  log('LIVE MAP NOT SET UP NOTE:', /Settings → API Keys/.test(note) && /511wi\.gov/.test(note) ? 'OK' : `FAIL (${JSON.stringify(note)})`)
  const noAlerts = await api('/crewtak/roads/alerts', {}, token)
  const anonAlerts = await fetch(`${BASE}/api/v1/crewtak/roads/alerts`)
  log('ROAD ALERTS API WITHOUT KEY:', noAlerts?.configured === false ? 'OK' : `FAIL (${JSON.stringify(noAlerts)})`,
    '| needs login:', anonAlerts.status === 401 ? 'OK' : `FAIL (${anonAlerts.status})`)
  // A key saved in Settings → API Keys is used right away. This one is made
  // up, so 511WI should refuse it; the answer must never repeat the key.
  const saved = await api('/crewtak/api-keys', { method: 'POST', body: JSON.stringify({ domain: 'https://511wi.gov', key: 'smokeNotARealKey0000', note: 'smoke' }) }, token)
  const withKey = await api('/crewtak/roads/cameras', {}, token)
  log('511 KEY FROM API KEYS:', withKey?.configured !== false && !JSON.stringify(withKey).includes('smokeNot') ? 'OK' : 'FAIL', JSON.stringify(withKey).slice(0, 200))
  const row511 = (saved?.res || []).find(k => k.domain.includes('511wi.gov'))
  await api(`/crewtak/api-keys/${row511?.id}`, { method: 'DELETE' }, token)
  const keyGone = await api('/crewtak/roads/cameras', {}, token)
  log('511 KEY REMOVED:', keyGone?.configured === false ? 'OK' : `FAIL (${JSON.stringify(keyGone).slice(0, 200)})`)
  const view = id => ({ id, description: '', videoUrl: `https://cameras.invalid/${id}.m3u8`, pageUrl: `https://511wi.gov/map/Cctv/${id}` })
  const fake = {
    configured: true, radiusMiles: 15, stale: false,
    res: [
      { id: 1, roadway: 'I-41', direction: 'Unknown', location: 'Smoke Camera One', latitude: 44.2994, longitude: -88.4465, miles: 4.6, views: [view(11), view(12)] },
      { id: 2, roadway: 'WIS 441', direction: 'Unknown', location: 'Smoke Camera Two', latitude: 44.24, longitude: -88.37, miles: 7.5, views: [view(21)] },
    ],
  }
  await page.route('**/crewtak/roads/cameras', r => r.fulfill({ json: fake }))
  try {
    await shot('11d2-live-map-cameras', '/map')
    const pins = await page.locator('.leaflet-marker-icon[title^="Smoke Camera"]').count()
    const rows = await page.locator('[data-testid^=camera-row-]').count()
    log('LIVE MAP CAMERAS:', pins === 2 && rows === 2 ? 'OK' : `FAIL (${pins} pins, ${rows} rows)`)
    const credit = await page.getByTestId('wisdot-credit').first().innerText().catch(() => '')
    log('LIVE MAP WISDOT CREDIT:', /WisDOT/.test(credit) && /©/.test(credit) ? 'OK' : `FAIL (${JSON.stringify(credit)})`)
    await page.getByTestId('camera-row-1').click()
    await page.getByTestId('camera-dialog').waitFor({ timeout: 5000 })
    const views = await page.getByTestId('camera-dialog').getByRole('button', { name: /^View \d$/ }).count()
    log('LIVE MAP CAMERA DIALOG:', views === 2 ? 'OK' : `FAIL (${views} views)`)
  } catch (e) {
    log('LIVE MAP CAMERAS flow failed:', e.message)
  }
  await page.unroute('**/crewtak/roads/cameras')
}
await shot('11e-extinguishers', '/extinguishers')
// Pass-On Log (placeholder) and Resources → Contacts (added 22 Nov 2026).
await shot('11f-pass-on', '/pass-on')
await shot('11g-resources', '/resources')
{
  const card = await page.getByTestId('resources-contacts').innerText().catch(() => '')
  log('RESOURCES CONTACTS LINK:', /Contacts/.test(card) && /2 saved/.test(card) ? 'OK' : `FAIL (${JSON.stringify(card)})`)
}
try {
  await page.getByTestId('resources-contacts').click()
  await page.waitForTimeout(1500)
  log('RESOURCES -> CONTACTS:', new URL(page.url()).pathname === '/resources/contacts' ? 'OK' : `FAIL (${page.url()})`)
  await shot('11h-contacts', null, { wait: 500 })
  const rows = page.locator('[data-testid^=contact-row-]')
  const first = await rows.first().innerText().catch(() => '')
  log('CONTACTS PAGE LIST:', (await rows.count()) === 2 && /\(920\) 555-0142/.test(first) ? 'OK' : `FAIL (${JSON.stringify(first)})`)
  // Add through the form: an error first, then a good one.
  await page.getByRole('button', { name: /^add contact$/i }).first().click()
  await page.waitForTimeout(400)
  const form = page.getByTestId('contact-form')
  await form.getByLabel('Name').fill('TSA Checkpoint')
  await form.getByRole('button', { name: /^add contact$/i }).click()
  await page.waitForTimeout(400)
  const err = await page.getByTestId('contact-error').innerText().catch(() => '')
  log('CONTACTS FORM NEEDS PHONE/EMAIL:', /phone number or an email/.test(err) ? 'OK' : `FAIL (${JSON.stringify(err)})`)
  await form.getByLabel('Phone', { exact: true }).fill('1 920 555 0100 ext 12')
  await page.screenshot({ path: `${OUT}/11i-contacts-add.png` })
  await form.getByRole('button', { name: /^add contact$/i }).click()
  await page.waitForTimeout(1500)
  const tsa = rows.filter({ hasText: 'TSA Checkpoint' })
  const tsaText = await tsa.first().innerText().catch(() => '')
  const tel = await tsa.first().locator('a[href^="tel:"]').getAttribute('href').catch(() => '')
  log('CONTACTS ADDED THROUGH FORM:', /\(920\) 555-0100 ext 12/.test(tsaText) && tel === 'tel:19205550100,12' ? 'OK' : `FAIL (${JSON.stringify(tsaText)} ${tel})`)
  // Search by phone digits.
  await page.getByLabel('Search contacts').fill('555-0100')
  await page.waitForTimeout(300)
  log('CONTACTS SEARCH:', (await rows.count()) === 1 ? 'OK' : `FAIL (${await rows.count()})`)
  await page.getByLabel('Search contacts').fill('')
  // Edit, then delete with two taps.
  await page.getByRole('button', { name: 'Edit TSA Checkpoint' }).click()
  await page.waitForTimeout(300)
  await page.getByTestId('contact-form').getByLabel('Email').fill('tsa@example.gov')
  // A second number with a typed description.
  await page.getByTestId('contact-form').getByLabel('Description for phone 1').fill('Checkpoint desk')
  await page.getByTestId('contact-add-phone').click()
  await page.waitForTimeout(200)
  await page.getByTestId('contact-form').getByLabel('Phone 2', { exact: true }).fill('920-555-0101')
  await page.getByTestId('contact-form').getByLabel('Description for phone 2').fill('Supervisor cell')
  await page.screenshot({ path: `${OUT}/11k-contacts-two-phones.png` })
  await page.getByTestId('contact-form').getByRole('button', { name: /^save$/i }).click()
  await page.waitForTimeout(1500)
  const mail = await tsa.first().locator('a[href^="mailto:"]').count()
  log('CONTACTS EDIT THROUGH PAGE:', mail === 1 ? 'OK' : 'FAIL')
  const tels = await tsa.first().locator('a[href^="tel:"]').count()
  const tsaText2 = await tsa.first().innerText().catch(() => '')
  log('CONTACTS SEVERAL PHONES:', tels === 2 && /Supervisor cell/.test(tsaText2) && /Checkpoint desk/.test(tsaText2) ? 'OK' : `FAIL (${tels} ${JSON.stringify(tsaText2)})`)
  await page.getByLabel('Search contacts').fill('supervisor')
  await page.waitForTimeout(300)
  log('CONTACTS SEARCH DESCRIPTION:', (await rows.count()) === 1 ? 'OK' : `FAIL (${await rows.count()})`)
  await page.getByLabel('Search contacts').fill('')
  await page.waitForTimeout(300)
  await shot('11j-contacts-after-add', null, { wait: 300 })
  await page.getByRole('button', { name: 'Delete TSA Checkpoint' }).click()
  await page.waitForTimeout(300)
  await page.getByTestId('contact-confirm-delete').click()
  await page.waitForTimeout(1500)
  await page.reload()
  await page.waitForTimeout(2000)
  log('CONTACTS DELETED THROUGH PAGE:', (await rows.filter({ hasText: 'TSA Checkpoint' }).count()) === 0 ? 'OK' : 'FAIL')
} catch (e) {
  log('CONTACTS page flow failed:', e.message)
}
// Resources → Policies / Union Docs pages.
try {
  await page.goto(`${BASE}/resources`)
  await page.waitForTimeout(2000)
  const pol = await page.getByTestId('resources-policies').innerText().catch(() => '')
  const uni = await page.getByTestId('resources-union').count()
  log('RESOURCES DOCUMENT BLOCKS:', /Policies/.test(pol) && /2 documents/.test(pol) && uni === 0 ? 'OK' : `FAIL (${JSON.stringify(pol)} ${JSON.stringify(uni)})`)
  await page.getByTestId('resources-policies').click()
  await page.waitForTimeout(1500)
  log('RESOURCES -> POLICIES:', new URL(page.url()).pathname === '/resources/policies' ? 'OK' : `FAIL (${page.url()})`)
  await shot('11k-policies', null, { wait: 500 })
  const drows = page.locator('[data-testid^=document-row-]')
  const firstDoc = await drows.first().innerText().catch(() => '')
  log('POLICIES PAGE LIST:', (await drows.count()) === 2 && /SOG A3/.test(firstDoc) && /PDF/.test(firstDoc) ? 'OK' : `FAIL (${JSON.stringify(firstDoc)})`)
  const openHref = await drows.filter({ hasText: 'SOG A22 Holdovers' }).getByTestId('document-open').getAttribute('href').catch(() => '')
  log('POLICIES OPEN LINK:', /\/api\/v1\/crewtak\/document-files\/\d+\?exp=/.test(openHref || '') ? 'OK' : `FAIL (${openHref})`)
  await drows.filter({ hasText: 'SOG A22 Holdovers' }).getByTestId('document-history-toggle').click()
  await page.waitForTimeout(300)
  log('POLICIES HISTORY:', (await page.locator('[data-testid^=document-version-]').count()) === 1 ? 'OK' : 'FAIL')
  // Upload through the page.
  await page.getByTestId('document-upload').click()
  await page.waitForTimeout(300)
  const dform = page.getByTestId('document-form')
  await dform.getByTestId('document-file-input').setInputFiles({ name: 'Bloodborne_Pathogens.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.4\n% smoke page upload\n%%EOF\n') })
  await page.waitForTimeout(300)
  const prefilled = await dform.getByLabel('Title').inputValue().catch(() => '')
  await page.screenshot({ path: `${OUT}/11l-policies-upload.png` })
  await dform.getByRole('button', { name: /^upload$/i }).click()
  await page.waitForTimeout(2000)
  log('POLICIES UPLOAD THROUGH PAGE:', prefilled === 'Bloodborne Pathogens' && (await drows.count()) === 3 ? 'OK' : `FAIL (${prefilled} ${await drows.count()})`)
  await page.getByLabel('Search Policies').fill('holdover')
  await page.waitForTimeout(300)
  log('POLICIES SEARCH:', (await drows.count()) === 1 ? 'OK' : `FAIL (${await drows.count()})`)
  await page.getByLabel('Search Policies').fill('')
  await page.getByRole('button', { name: 'Delete Bloodborne Pathogens' }).click()
  await page.waitForTimeout(300)
  await page.getByTestId('document-confirm-delete').click()
  await page.waitForTimeout(1500)
  log('POLICIES DELETED THROUGH PAGE:', (await drows.filter({ hasText: 'Bloodborne' }).count()) === 0 ? 'OK' : 'FAIL')
} catch (e) {
  log('DOCUMENTS page flow failed:', e.message)
}
// Resources → Module Settings page (added 2 Dec 2026): gear on the hub,
// add a block, reorder, hide, delete.
try {
  await page.goto(`${BASE}/resources`)
  await page.waitForTimeout(2000)
  const crash = await page.getByTestId('resources-crash-charts').innerText().catch(() => '')
  log('RESOURCES CRASH CHARTS BLOCK:', /Crash Charts/.test(crash) && /2 documents/.test(crash) ? 'OK' : `FAIL (${JSON.stringify(crash)})`)
  await page.getByTestId('resources-settings').click()
  await page.waitForTimeout(1500)
  log('RESOURCES GEAR -> SETTINGS:', new URL(page.url()).pathname === '/resources/settings' ? 'OK' : `FAIL (${page.url()})`)
  await shot('11m2-resource-settings', null, { wait: 500 })
  const brows = page.locator('[data-testid^=block-row-]')
  log('MODULE SETTINGS LIST:', (await brows.count()) === 4 ? 'OK' : `FAIL (${await brows.count()})`)
  // Add a block: admins-only uploads, PDF only.
  await page.getByTestId('block-add').click()
  await page.waitForTimeout(300)
  const bform = page.getByTestId('block-form')
  await bform.getByLabel('Name').fill('SOP Binders')
  await bform.getByRole('button', { name: 'Icon book' }).click()
  // Joy lays each radio / checkbox input over its whole row, label included,
  // so tap the inputs themselves.
  await bform.getByTestId('block-manage-access-admins').click()
  for (const t of ['word', 'excel', 'image']) {
    await bform.getByTestId(`block-type-${t}`).click()
    await page.waitForTimeout(150)
  }
  const picked = await bform.locator('[data-selected=true]').getAttribute('aria-label').catch(() => '')
  const checked = await bform.getByTestId('block-file-types').locator('input:checked').count()
  log('MODULE SETTINGS FORM:', picked === 'Icon book' && checked === 1 ? 'OK' : `FAIL (${picked} ${checked} checked)`)
  await page.screenshot({ path: `${OUT}/11m3-resource-settings-add.png` })
  await bform.getByRole('button', { name: /^add block$/i }).click()
  await page.waitForTimeout(1500)
  const sop = await page.getByTestId('block-row-sop-binders').innerText().catch(() => '')
  log('MODULE SETTINGS ADD BLOCK:', (await brows.count()) === 5 && /Manage: Admins only/.test(sop) && /PDF/.test(sop) && !/Word/.test(sop) ? 'OK' : `FAIL (${await brows.count()} ${JSON.stringify(sop)})`)
  await page.getByRole('button', { name: 'Move SOP Binders up' }).click()
  await page.waitForTimeout(1500)
  const order = await brows.evaluateAll(els => els.map(e => e.dataset.testid))
  log('MODULE SETTINGS REORDER:', order[3] === 'block-row-sop-binders' ? 'OK' : `FAIL (${order})`)
  // Hide Policies.
  await page.getByRole('button', { name: 'Edit Policies' }).click()
  await page.waitForTimeout(300)
  await page.getByTestId('block-form').getByTestId('block-hidden').click()
  await page.getByTestId('block-form').getByRole('button', { name: /^save$/i }).click()
  await page.waitForTimeout(1500)
  log('MODULE SETTINGS HIDE:', /Hidden/.test(await page.getByTestId('block-row-policies').innerText().catch(() => '')) ? 'OK' : 'FAIL')
  await shot('11m4-resource-settings-after', null, { wait: 300 })
  await page.goto(`${BASE}/resources`)
  await page.waitForTimeout(2000)
  const hubUnion = await page.getByTestId('resources-policies').count()
  const hubSop = await page.getByTestId('resources-sop-binders').innerText().catch(() => '')
  log('RESOURCES HUB AFTER SETTINGS:', hubUnion === 0 && /SOP Binders/.test(hubSop) && /0 documents/.test(hubSop) ? 'OK' : `FAIL (${hubUnion} ${JSON.stringify(hubSop)})`)
  await shot('11m5-resources-after-settings', null, { wait: 300 })
  // Put things back: show Policies, delete the new block (two taps).
  await page.goto(`${BASE}/resources/settings`)
  await page.waitForTimeout(2000)
  await page.getByRole('button', { name: 'Edit Policies' }).click()
  await page.waitForTimeout(300)
  await page.getByTestId('block-form').getByTestId('block-hidden').click()
  await page.getByTestId('block-form').getByRole('button', { name: /^save$/i }).click()
  await page.waitForTimeout(1500)
  await page.getByRole('button', { name: 'Edit SOP Binders' }).click()
  await page.waitForTimeout(300)
  await page.getByRole('button', { name: 'Delete SOP Binders' }).click()
  await page.waitForTimeout(300)
  await page.getByTestId('block-confirm-delete').click()
  await page.waitForTimeout(1500)
  log('MODULE SETTINGS DELETE BLOCK:', (await brows.count()) === 4 && !/Hidden/.test(await page.getByTestId('block-row-policies').innerText().catch(() => 'Hidden')) ? 'OK' : `FAIL (${await brows.count()})`)
  await shot('11m6-crash-charts', '/resources/crash-charts', { wait: 1500 })
  log('CRASH CHARTS PAGE:', (await page.locator('[data-testid^=document-row-]').count()) === 2 ? 'OK' : 'FAIL')
} catch (e) {
  log('MODULE SETTINGS page flow failed:', e.message)
}
// Passwords & PINs page (added 2 Dec 2026): masked until the eye is tapped,
// greyed "No username", hides again after 30 s, add / delete, viewing log.
try {
  await shot('11m7-passwords', '/resources/passwords-pins', { wait: 2000 })
  const srows = page.locator('[data-testid^=secret-row-]')
  const gateRow = srows.filter({ hasText: 'Gate 3 keypad' })
  const wifiRow = srows.filter({ hasText: 'Station Wi-Fi' })
  const noUser = await gateRow.getByTestId('secret-username').getAttribute('data-empty').catch(() => null)
  const noUserText = await gateRow.getByTestId('secret-username').innerText().catch(() => '')
  const hasUser = await wifiRow.getByTestId('secret-username').getAttribute('data-empty').catch(() => 'x')
  const masked = await gateRow.getByTestId('secret-value').innerText().catch(() => '')
  const html = await page.content()
  log('PASSWORDS PAGE LIST:', (await srows.count()) === 2 && masked === '••••••••' && !html.includes('8675') ? 'OK' : `FAIL (${await srows.count()} ${masked})`,
    '| no username greyed:', noUser === 'true' && /No username/.test(noUserText) && hasUser === null ? 'OK' : `FAIL (${noUser} ${hasUser})`)
  await gateRow.getByTestId('secret-eye').click()
  await page.waitForTimeout(1200)
  const shownTxt = await gateRow.getByTestId('secret-value').innerText().catch(() => '')
  const wifiStill = await wifiRow.getByTestId('secret-value').innerText().catch(() => '')
  await page.screenshot({ path: `${OUT}/11m8-passwords-shown.png` })
  log('PASSWORDS EYE SHOWS ONE:', shownTxt === '8675' && wifiStill === '••••••••' ? 'OK' : `FAIL (${shownTxt} ${wifiStill})`)
  await gateRow.getByTestId('secret-eye').click()
  await page.waitForTimeout(300)
  log('PASSWORDS EYE HIDES:', (await gateRow.getByTestId('secret-value').innerText().catch(() => '')) === '••••••••' ? 'OK' : 'FAIL')
  await wifiRow.getByTestId('secret-eye').click()
  await page.waitForTimeout(31500)
  log('PASSWORDS AUTO-HIDE 30 S:', (await wifiRow.getByTestId('secret-value').innerText().catch(() => '')) === '••••••••' ? 'OK' : 'FAIL')
  // Add one through the form, then delete it (two taps).
  await page.getByTestId('secret-add').click()
  await page.waitForTimeout(300)
  const sf = page.getByTestId('secret-form')
  await sf.getByLabel('Title').fill('Alarm panel')
  await sf.getByLabel('Password or PIN').fill('2468')
  await sf.getByLabel('Notes').fill('Front hall')
  await page.screenshot({ path: `${OUT}/11m9-passwords-add.png` })
  await sf.getByRole('button', { name: /^add entry$/i }).click()
  await page.waitForTimeout(1500)
  log('PASSWORDS ADDED THROUGH FORM:', (await srows.count()) === 3 && /Alarm panel/.test(await srows.first().innerText().catch(() => '')) ? 'OK' : `FAIL (${await srows.count()})`)
  await page.getByTestId('secret-log-toggle').click()
  await page.waitForTimeout(1200)
  const logRows = page.getByTestId('secret-log-row')
  log('PASSWORDS VIEWING LOG:', (await logRows.count()) === 3 && /viewed Station Wi-Fi/.test(await logRows.first().innerText().catch(() => '')) ? 'OK' : `FAIL (${await logRows.count()})`)
  await shot('11m10-passwords-log', null, { wait: 300 })
  await page.getByRole('button', { name: 'Delete Alarm panel' }).click()
  await page.waitForTimeout(300)
  await page.getByTestId('secret-confirm-delete').click()
  await page.waitForTimeout(1500)
  log('PASSWORDS DELETED THROUGH PAGE:', (await srows.count()) === 2 ? 'OK' : `FAIL (${await srows.count()})`)
} catch (e) {
  log('PASSWORDS page flow failed:', e.message)
}
// Shopping List page (added 1 Dec 2026).
try {
  await shot('11n-shopping', '/shopping', { wait: 2000 })
  const rows = page.locator('[data-testid^=shopping-row-]')
  const added = await rows.first().getByTestId('shopping-added').innerText().catch(() => '')
  log('SHOPPING PAGE LIST:', (await rows.count()) === 3 && /^Added by .+ · [A-Z][a-z]{2} \d{1,2}, \d{4}$/.test(added) ? 'OK' : `FAIL (${await rows.count()} ${JSON.stringify(added)})`)
  const notes = await rows.filter({ hasText: 'USB-C charger' }).first().getByTestId('shopping-notes').innerText().catch(() => '')
  log('SHOPPING PAGE NOTES:', notes === 'for tablet in 31' ? 'OK' : `FAIL (${JSON.stringify(notes)})`)
  // Add through the form: an error first, then a good one (shows last).
  await page.getByRole('button', { name: /^add item$/i }).first().click()
  await page.waitForTimeout(400)
  const form = page.getByTestId('shopping-form')
  await form.getByLabel('Notes').fill('size C')
  await form.getByRole('button', { name: /^add item$/i }).click()
  await page.waitForTimeout(400)
  const err = await page.getByTestId('shopping-error').innerText().catch(() => '')
  log('SHOPPING FORM NEEDS ITEM:', /needed/.test(err) ? 'OK' : `FAIL (${JSON.stringify(err)})`)
  await form.getByLabel('Item').fill('C-batteries')
  await page.screenshot({ path: `${OUT}/11o-shopping-add.png` })
  await form.getByRole('button', { name: /^add item$/i }).click()
  await page.waitForTimeout(1500)
  const last = await rows.last().innerText().catch(() => '')
  log('SHOPPING ADDED THROUGH FORM:', (await rows.count()) === 4 && /C-batteries/.test(last) && /size C/.test(last) && /Added by/.test(last) ? 'OK' : `FAIL (${JSON.stringify(last)})`)
  // Edit, then delete with two taps.
  await page.getByRole('button', { name: 'Edit C-batteries' }).click()
  await page.waitForTimeout(300)
  await page.getByTestId('shopping-form').getByLabel('Item').fill('C-batteries (8 pack)')
  await page.getByTestId('shopping-form').getByRole('button', { name: /^save$/i }).click()
  await page.waitForTimeout(1500)
  log('SHOPPING EDIT THROUGH PAGE:', (await rows.filter({ hasText: 'C-batteries (8 pack)' }).count()) === 1 ? 'OK' : 'FAIL')
  await shot('11p-shopping-after-add', null, { wait: 300 })
  await page.getByRole('button', { name: 'Delete C-batteries (8 pack)' }).click()
  await page.waitForTimeout(300)
  await page.getByTestId('shopping-confirm-delete').click()
  await page.waitForTimeout(1500)
  await page.reload()
  await page.waitForTimeout(2000)
  log('SHOPPING DELETED THROUGH PAGE:', (await rows.filter({ hasText: 'C-batteries' }).count()) === 0 && (await rows.count()) === 3 ? 'OK' : 'FAIL')
} catch (e) {
  log('SHOPPING page flow failed:', e.message)
}
// Regulated Garbage page.
try {
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`${BASE}/garbage`)
  await page.waitForTimeout(2000)
  await page.getByRole('button', { name: /^add regulated garbage$/i }).click()
  const form = page.getByTestId('garbage-form')
  await form.getByRole('button', { name: /^add event$/i }).click()
  await page.waitForTimeout(300)
  const err = await page.getByTestId('garbage-form-error').innerText().catch(() => '')
  await form.getByLabel('Arrival time').fill(new Date(Date.now() + 2 * 60000).toTimeString().slice(0, 5))
  await form.getByLabel('Flight origination').fill('Bahamas')
  await form.getByLabel('Notes (optional)').fill('Gate 5')
  await form.getByTestId('garbage-file-input').setInputFiles({ name: 'bahamas email.pdf', mimeType: 'application/pdf', buffer: Buffer.from(await SMOKE_PDF('bahamas').arrayBuffer()) })
  await page.waitForTimeout(300)
  await page.screenshot({ path: `${OUT}/25a-garbage-form.png` })
  await form.getByRole('button', { name: /^add event$/i }).click()
  await page.waitForTimeout(2500)
  const line = page.locator('[data-testid^=garbage-line-]').filter({ hasText: 'Bahamas' })
  const link = await line.getByTestId('garbage-file-link').innerText().catch(() => '')
  log('GARBAGE PAGE FORM CHECK:', /arrival date/i.test(err) ? 'OK' : `FAIL (${err})`, '| added:', (await line.count()) === 1 ? 'OK' : 'FAIL', '| file:', /bahamas email\.pdf/.test(link) ? 'OK' : `FAIL (${link})`)
  await line.getByTestId('garbage-done').click()
  await page.waitForTimeout(1200)
  const status = await line.getAttribute('data-status')
  const deco = await line.locator('p', { hasText: 'Bahamas' }).first().evaluate(el => getComputedStyle(el).textDecorationLine)
  await shot('25b-garbage', null, { wait: 300, fullPage: true })
  log('GARBAGE PAGE DONE:', status === 'done' && deco.includes('line-through') ? 'OK' : `FAIL (${status} ${deco})`, '| undo offered:', (await line.getByTestId('garbage-undo').count()) === 1 ? 'OK' : 'FAIL')
  await line.getByRole('button', { name: /^edit bahamas$/i }).click()
  await page.getByTestId('garbage-edit').getByLabel('Flight origination').fill('Nassau, Bahamas')
  await page.getByTestId('garbage-edit').getByRole('button', { name: /^save$/i }).click()
  await page.waitForTimeout(1200)
  const renamed = await page.locator('[data-testid^=garbage-line-]').filter({ hasText: 'Nassau, Bahamas' }).count()
  await page.getByTestId('garbage-settings').click()
  await page.waitForTimeout(400)
  await page.screenshot({ path: `${OUT}/25c-garbage-settings.png` })
  log('GARBAGE PAGE EDIT:', renamed === 1 ? 'OK' : 'FAIL', '| settings:', (await page.getByTestId('garbage-settings-dialog').count()) === 1 ? 'OK' : 'FAIL')
} catch (e) {
  log('GARBAGE page flow failed:', e.message)
}
// Fire Extinguishers page.
try {
  await page.goto(`${BASE}/extinguishers`)
  await page.waitForTimeout(2000)
  const row = k => page.getByTestId(`extinguisher-${k}`)
  await row('t-hangars').getByRole('button', { name: /^done$/i }).click()
  await page.waitForTimeout(1000)
  await row('vehicles').getByRole('button', { name: /^issue$/i }).click()
  await row('vehicles').getByRole('button', { name: /^save$/i }).click()
  await page.waitForTimeout(300)
  const err = await row('vehicles').innerText()
  await row('vehicles').getByLabel("What's wrong").fill('Truck 31: pin missing')
  await page.screenshot({ path: `${OUT}/27a-extinguisher-issue.png` })
  await row('vehicles').getByRole('button', { name: /^save$/i }).click()
  await page.waitForTimeout(1000)
  await row('rental-cars').getByRole('button', { name: /^done$/i }).click()
  await page.waitForTimeout(1000)
  await page.reload()
  await page.waitForTimeout(2000)
  const t = await row('t-hangars').innerText()
  const v = await row('vehicles').innerText()
  const deco = await row('t-hangars').locator('p').first().evaluate(el => getComputedStyle(el).textDecorationLine)
  await shot('27b-extinguishers', null, { wait: 300, fullPage: true })
  log('EXTINGUISHERS PAGE DONE:', deco.includes('line-through') && /Crew Test.*by hand/i.test(t.replace(/\s+/g, ' ')) ? 'OK' : `FAIL (${deco} ${t})`,
    '| issue flagged:', /issue found/i.test(v) && /pin missing/.test(v) ? 'OK' : `FAIL (${v})`,
    '| note needed:', /what's wrong/i.test(err) ? 'OK' : 'FAIL')
  await row('rental-cars').getByRole('button', { name: /^undo$/i }).click()
  await page.waitForTimeout(1000)
  log('EXTINGUISHERS PAGE UNDO:', (await row('rental-cars').getByRole('button', { name: /^done$/i }).count()) === 1 ? 'OK' : 'FAIL')
} catch (e) {
  log('EXTINGUISHERS page flow failed:', e.message)
}
// API Keys page.
try {
  await shot('26a-settings-api-keys', '/settings', { wait: 1500, fullPage: true })
  log('API KEYS IN SETTINGS:', (await page.getByText('API Keys', { exact: true }).count()) > 0 ? 'OK' : 'FAIL')
  await page.goto(`${BASE}/settings/api-keys`)
  await page.waitForTimeout(1500)
  await page.getByRole('button', { name: /^add new$/i }).click()
  const form = page.getByTestId('api-key-form')
  await form.getByLabel('Domain').fill('https://metar.example.com')
  await form.getByLabel('API key').fill('another_key_987654321')
  await form.getByLabel('Note (optional)').fill('Weather')
  await page.screenshot({ path: `${OUT}/26b-api-key-form.png` })
  await form.getByRole('button', { name: /^save$/i }).click()
  await page.waitForTimeout(1200)
  await shot('26c-api-keys', null, { wait: 300 })
  const row = page.locator('[data-testid^=api-key-]').filter({ hasText: 'metar.example.com' })
  const text = await row.innerText().catch(() => '')
  log('API KEYS PAGE ADD:', /•+4321/.test(text) && /Weather/.test(text) ? 'OK' : `FAIL (${text})`)
  log('API KEYS PAGE NO TEST BUTTON FOR UNKNOWN:', (await row.getByRole('button', { name: /^test/i }).count()) === 0 ? 'OK' : 'FAIL')
  // Test button, with a made-up key.
  const en = await api('/crewtak/api-keys', { method: 'POST', body: JSON.stringify({ domain: 'app.emergencynetworking.com', key: 'smokeNotARealKey0000' }) }, token)
  await page.reload()
  await page.waitForTimeout(1500)
  await page.getByRole('button', { name: 'Test app.emergencynetworking.com' }).click()
  const said = await page.getByTestId('key-test-result').innerText({ timeout: 12000 }).catch(() => '')
  await shot('26d-api-key-test', null, { wait: 300 })
  log('API KEYS PAGE TEST:', /Emergency Networking/.test(said) ? 'OK' : 'FAIL', `(${said})`)
  await api(`/crewtak/api-keys/${(en?.res || []).find(k => k.domain.includes('emergency'))?.id}`, { method: 'DELETE' }, token)
  await row.getByRole('button', { name: /^delete/i }).click()
  await page.getByTestId('api-key-confirm-delete').click()
  await page.waitForTimeout(1200)
  log('API KEYS PAGE DELETE:', (await page.getByText('metar.example.com').count()) === 0 ? 'OK' : 'FAIL')
} catch (e) {
  log('API KEYS page flow failed:', e.message)
}
// Shift History page.
try {
  let hist
  for (let i = 0; i < 20; i++) {
    hist = await api('/crewtak/shift-history?q=watch', {}, token)
    if (hist?.total > 0) break
    await page.waitForTimeout(5000)
  }
  log('SHIFT HISTORY RECORDED:', hist?.res?.[0]?.tour === historyTour && hist?.res?.[0]?.shift === 'C' && hist?.hits === 2 ? 'OK' : `FAIL (${JSON.stringify(hist).slice(0, 300)})`)
  await shot('27a-history', '/history', { wait: 2000 })
  await page.getByLabel('Search shift history').fill('crew test 3a day 1')
  await page.waitForTimeout(1500)
  const found = await page.getByTestId('history-found').innerText()
  const matches = await page.getByTestId('history-matches').first().innerText().catch(() => '')
  await page.screenshot({ path: `${OUT}/27b-history-search.png` })
  log('SHIFT HISTORY SEARCH:', found, '|', matches, /1 shift · 1 match$/.test(found) && /3a – 7a/.test(matches) ? 'OK' : 'FAIL')
  await page.getByTestId(`history-shift-${historyTour}`).getByRole('button').first().click()
  await page.waitForTimeout(500)
  const details = (await page.getByTestId('history-details').innerText()).replace(/\s+/g, ' ')
  await shot('27c-history-open', null, { wait: 300, fullPage: true })
  log('SHIFT HISTORY DETAILS:', /Captain's Crew Test/.test(details) && /Chili/.test(details) && /5181 Crash Truck/.test(details) ? 'OK' : `FAIL (${details})`)
  await page.getByLabel('Search shift history').fill('nobody here')
  await page.waitForTimeout(1500)
  log('SHIFT HISTORY NO MATCH:', (await page.getByText('No shifts match').count()) === 1 ? 'OK' : 'FAIL')
} catch (e) {
  log('SHIFT HISTORY page flow failed:', e.message)
}
// IAFF Union: the smoke account (APSadmin) isn't a union member, so no nav
// item and the page says it's members only.
{
  const unionLink = await page.getByRole('link', { name: /^IAFF Union$/ }).count()
  await page.goto(`${BASE}/union`)
  await page.waitForTimeout(1500)
  const notMember = await page.getByTestId('union-not-member').count()
  log('IAFF UNION HIDDEN FOR NON-MEMBER:', unionLink === 0 && notMember === 1 ? 'OK' : `FAIL (${unionLink} ${notMember})`)
  // Old Union Docs links land in the module, still members only.
  await page.goto(`${BASE}/resources/union`)
  await page.waitForTimeout(1500)
  const docsBlocked = (await page.getByTestId('union-not-member').count()) === 1 && (await page.getByTestId('documents-list').count()) === 0
  log('UNION DOCS HIDDEN FOR NON-MEMBER:', new URL(page.url()).pathname === '/union/docs' && docsBlocked ? 'OK' : `FAIL (${page.url()})`)
  // A union member (smokeshift, role Crew) opens Union Docs from the module.
  const uctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, timezoneId: 'America/Chicago', locale: 'en-US' })
  try {
    const up = await uctx.newPage()
    await up.goto(`${BASE}/login`)
    await up.waitForTimeout(1500)
    await up.getByPlaceholder(/username/i).fill('smokeshift')
    await up.getByPlaceholder(/password/i).fill('shift-pass-1')
    await up.getByRole('button', { name: /sign in/i }).click()
    await up.waitForURL(u => !u.pathname.startsWith('/login'), { timeout: 20000 })
    await up.waitForTimeout(2000)
    await up.goto(`${BASE}/union`)
    await up.waitForTimeout(2000)
    const row = await up.getByTestId('union-docs').innerText().catch(() => '')
    await up.screenshot({ path: `${OUT}/23-union.png` })
    log('IAFF UNION -> UNION DOCS BLOCK:', /Union Docs/.test(row) && /1 document\b/.test(row) ? 'OK' : `FAIL (${JSON.stringify(row)})`)
    await up.getByTestId('union-docs').click()
    await up.waitForTimeout(2000)
    await up.screenshot({ path: `${OUT}/23b-union-docs.png` })
    log('UNION DOCS PAGE:', new URL(up.url()).pathname === '/union/docs' && (await up.locator('[data-testid^=document-row-]').count()) === 1 && (await up.getByTestId('document-upload').count()) === 0 ? 'OK' : `FAIL (${up.url()})`)
    await up.goto(`${BASE}/resources`)
    await up.waitForTimeout(2000)
    log('UNION DOCS GONE FROM RESOURCES:', (await up.getByTestId('resources-policies').count()) === 1 && (await up.getByTestId('resources-union').count()) === 0 ? 'OK' : 'FAIL')
  } catch (e) {
    log('UNION member page flow failed:', e.message)
  }
  await uctx.close()
  // Crew Users shows the box.
  await page.goto(`${BASE}/settings/subaccounts`)
  await page.waitForTimeout(2000)
  const boxes = await page.getByTestId('crew-union').count()
  await page.screenshot({ path: `${OUT}/24-crew-union.png`, fullPage: true })
  log('CREW USERS UNION BOX:', boxes > 0 ? 'OK' : `FAIL (${boxes} on ${page.url()})`)
}
for (const name of ['Schedule', 'Live Map', 'Fire Extinguishers', 'Pass-On Log', 'Resources', 'Shopping List', 'Regulated Garbage', 'Shift History']) {
  const inNav = await page.getByRole('link', { name: new RegExp(`^${name}$`) }).count()
  log(`${name} in side nav:`, inNav > 0 ? 'OK' : 'FAIL')
}
// Nav drawer
await page.goto(`${BASE}/tasks`)
await page.waitForTimeout(2000)
await page.getByRole('button', { name: /open menu/i }).first().click().catch(() => {})
await shot('12-nav', null, { wait: 800 })

// AWS page: add an event through the form (date, start/end, door, live
// duration) past the latest end so the warning must be confirmed, then delete
// it with the two-tap delete. Also: Add a row, and the admin gear → settings.
{
  const chi = ms => {
    const parts = Object.fromEntries(
      new Intl.DateTimeFormat('en-CA', { timeZone: 'America/Chicago', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
        .formatToParts(new Date(ms)).map(p => [p.type, p.value]),
    )
    return { date: `${parts.year}-${parts.month}-${parts.day}`, hhmm: `${parts.hour}${parts.minute}` }
  }
  const s0 = chi(Date.now() + 30 * 60000)
  const e0 = chi(Date.now() + 75 * 60000)
  try {
    await page.setViewportSize({ width: 1440, height: 900 })
    await shot('19-aws', '/aws', { wait: 2500 })
    const navHasAws = await page.getByRole('link', { name: /^AWS$/ }).count()
    log('AWS in side nav:', navHasAws > 0 ? 'OK' : 'FAIL')
    // Latest end = the test event's start, so it ends after it.
    await api('/crewtak/aws-settings', { method: 'PUT', body: JSON.stringify({ earliestStart: '', latestEnd: s0.hhmm }) }, token)
    await page.reload()
    await page.waitForTimeout(2000)
    const gear = page.getByTestId('aws-settings')
    log('AWS GEAR (admin):', (await gear.count()) === 1 ? 'OK' : 'FAIL')
    await page.getByRole('button', { name: /add aws event/i }).click()
    await page.waitForTimeout(400)
    const form = page.getByTestId('aws-add-line')
    const labels = await form.locator('label').allInnerTexts()
    const order = labels.map(l => l.trim()).filter(l => ['Date', 'Start', 'End', 'Door'].includes(l)).join(',')
    log('AWS FORM ORDER:', order, order === 'Date,Start,End,Door' ? 'OK' : 'FAIL')
    await page.getByTestId('aws-add-row').click()
    await page.waitForTimeout(300)
    const twoRows = await form.locator('[data-testid^=aws-row-]').filter({ has: page.locator('input[type=date]') }).count()
    const twoLabel = await page.getByRole('button', { name: /^add 2 events$/i }).count()
    await page.screenshot({ path: `${OUT}/19a-aws-two-rows.png` })
    await page.getByRole('button', { name: /^remove row 2$/i }).click()
    await page.waitForTimeout(300)
    log('AWS ADD A ROW:', twoRows === 2 && twoLabel === 1 ? 'OK' : 'FAIL',
      '| row removed:', (await form.locator('input[type=date]').count()) === 1 ? 'OK' : 'FAIL')
    await form.locator('[role=combobox]').first().click()
    await page.waitForTimeout(300)
    await page.getByRole('option', { name: 'Basement' }).click()
    await form.locator('input[type=date]').fill(s0.date)
    await form.getByPlaceholder('1615').nth(0).fill(s0.hhmm)
    await form.getByPlaceholder('1615').nth(1).fill(e0.hhmm)
    await page.waitForTimeout(300)
    const dur = (await page.getByTestId('aws-duration').innerText()).trim()
    log('AWS form duration:', dur, dur === '45m' ? 'OK' : 'FAIL')
    await page.screenshot({ path: `${OUT}/19b-aws-add-line.png` })
    const outsideNote = await page.getByTestId('aws-row-1-outside').count()
    await page.getByRole('button', { name: /^add event$/i }).click()
    await page.waitForTimeout(800)
    const warning = page.getByTestId('aws-window-warning')
    const warned = await warning.count()
    await page.screenshot({ path: `${OUT}/19e-aws-window-warning.png` })
    log('AWS WINDOW WARNING:', warned === 1 && outsideNote === 1 ? 'OK' : 'FAIL',
      '| text:', (await warning.innerText().catch(() => '')).replace(/\s+/g, ' ').slice(0, 160))
    await page.getByTestId('aws-window-confirm').click()
    await page.waitForTimeout(1500)
    await api('/crewtak/aws-settings', { method: 'PUT', body: JSON.stringify({ earliestStart: '', latestEnd: '' }) }, token)
    const added = await page.locator('[data-testid^=aws-line-]').filter({ hasText: 'Basement' }).count()
    log('AWS added through form:', added === 1 ? 'OK' : 'FAIL')
    await shot('19c-aws-list', null, { wait: 300 })
    const line = page.locator('[data-testid^=aws-line-]').filter({ hasText: 'Basement' }).first()
    const trash = line.locator('button[aria-label^="Delete Basement"]')
    log('AWS delete button found:', await trash.count())
    await trash.click({ timeout: 8000 })
    await page.waitForTimeout(400)
    await page.screenshot({ path: `${OUT}/19d-aws-confirm-delete.png` })
    const confirm = page.getByTestId('aws-confirm-delete')
    log('AWS confirm button shown:', await confirm.count())
    await confirm.click({ timeout: 8000 })
    await page.waitForTimeout(1500)
    await page.reload()
    await page.waitForTimeout(2000)
    const left = await page.locator('[data-testid^=aws-line-]').filter({ hasText: 'Basement' }).count()
    log('AWS deleted through page:', left === 0 ? 'OK' : 'FAIL')
    const struck = await page.locator('[data-testid^=aws-line-][data-status=done]').count()
    const later = await page.getByText('Later shifts').count()
    log('AWS page shows done/later:', `done=${struck}`, later ? 'later=OK' : 'later=FAIL')
    await page.getByTestId('aws-settings').click()
    await page.waitForTimeout(1500)
    const onSettings = page.url().endsWith('/aws/settings')
    const doorRows = await page.locator('[data-testid^=aws-door-]').filter({ has: page.locator('button') }).count()
    await page.screenshot({ path: `${OUT}/19f-aws-settings.png`, fullPage: true })
    log('AWS GEAR -> SETTINGS:', onSettings ? 'OK' : 'FAIL', '| door rows:', doorRows,
      '| window boxes:', (await page.getByTestId('aws-earliest').count()) + (await page.getByTestId('aws-latest').count()) === 2 ? 'OK' : 'FAIL')
  } catch (e) {
    log('AWS page flow failed:', e.message)
  }
}
// Wall display at TV size
await page.setViewportSize({ width: 1920, height: 1080 })
await shot('13-display-tv', '/display', { wait: 6000 })
{
  const clock = (await page.getByTestId('display-clock').innerText().catch(() => '')).replace(/\s+/g, ' ')
  log('DISPLAY CLOCK:', clock, /\d\d:\d\d ?\| ?\d\d:\d\d ?Z/.test(clock) ? 'OK' : 'FAIL')
  const weather = (await page.getByTestId('weather-widget').innerText().catch(() => '')).replace(/\s+/g, ' ')
  log('DISPLAY WEATHER:', weather || '(missing)')
  const metar = (await page.getByTestId('metar-strip').innerText().catch(() => '')).replace(/\s+/g, ' ')
  log('DISPLAY METAR:', metar || '(none shown)')
  const watch = (await page.getByTestId('display-watch').innerText().catch(() => '')).replace(/\s+/g, ' ')
  log('DISPLAY WATCH:', watch, /DAY 1.*DAY 2/i.test(watch) ? 'OK' : 'FAIL')
  const logo = await page.locator('img[src*="logo"]').count()
  log('DISPLAY LOGO REMOVED:', logo === 0 ? 'OK' : 'FAIL')
  // Weather wording must not be cut off: every line fits its box.
  const cut = await page.getByTestId('weather-widget').evaluate(el =>
    [...el.querySelectorAll('p, span')].filter(n => n.scrollWidth > n.clientWidth + 1 || n.scrollHeight > n.clientHeight + 1).map(n => n.textContent),
  ).catch(e => [`error: ${e.message}`])
  const boardText = await page.evaluate(() => document.body.innerText)
  log('DISPLAY TASK COLUMNS HIDDEN:', !/OVERDUE|DUE TODAY|DONE THIS SHIFT/i.test(boardText) ? 'OK' : 'FAIL')
  const dinner = (await page.getByTestId('display-dinner').innerText().catch(() => '')).replace(/\s+/g, ' ')
  log('DISPLAY DINNER:', dinner, /DAY 1.*Tacos, rice and beans.*DAY 2/i.test(dinner) ? 'OK' : 'FAIL')
  const aws = (await page.getByTestId('display-aws').innerText().catch(() => '')).replace(/\s+/g, ' ')
  const statusOf = async id => (id ? await page.getByTestId(`display-aws-${id}`).getAttribute('data-status').catch(() => null) : 'skipped')
  const st = { running: await statusOf(awsIds.running), upcoming: await statusOf(awsIds.upcoming), done: await statusOf(awsIds.done) }
  const laterShown = await page.getByTestId(`display-aws-${awsIds.later}`).count()
  log('DISPLAY AWS:', aws, JSON.stringify(st),
    st.running === 'active' && st.upcoming === 'upcoming' && (st.done === 'done' || st.done === 'skipped') ? 'OK' : 'FAIL',
    '| later tour hidden:', laterShown === 0 && !/Allegiant/.test(aws) ? 'OK' : 'FAIL',
    '| not editable:', (await page.getByTestId('display-aws').locator('[role=button]').count()) === 0 ? 'OK' : 'FAIL')
  if (awsIds.done) {
    const deco = await page.getByTestId(`display-aws-${awsIds.done}`).locator('p').first().evaluate(el => getComputedStyle(el).textDecorationLine).catch(() => '')
    log('DISPLAY AWS done struck through:', deco, deco.includes('line-through') ? 'OK' : 'FAIL')
  }
  const garbage = (await page.getByTestId('display-garbage').innerText().catch(() => '')).replace(/\s+/g, ' ')
  const gStatus = await page.getByTestId(`display-garbage-${garbageIds.now}`).getAttribute('data-status').catch(() => null)
  log('DISPLAY GARBAGE:', garbage, gStatus === 'active' && !/GDL/.test(garbage) ? 'OK' : `FAIL (${gStatus})`)
  // Only the shift on duty's areas that are left (T-Hangars and Vehicles are done).
  const ext = (await page.getByTestId('display-extinguishers').innerText().catch(() => '')).replace(/\s+/g, ' ')
  const extShift = ['A', 'B', 'C'].find(s => new RegExp(`${s} Shift`, 'i').test(ext))
  const extLeft = Object.entries(extOpen).flatMap(([s, l]) => l.map(n => [s, n])).filter(([, n]) => ext.includes(n))
  const extWant = (extOpen[extShift] || []).filter(n => n !== 'T-Hangars' && n !== 'Vehicles').length
  log('DISPLAY EXTINGUISHERS:', ext, extShift && extLeft.length === extWant && extLeft.every(([s]) => s === extShift) ? 'OK' : `FAIL (${extShift} ${extLeft.length}/${extWant})`)
  log('DISPLAY ROADS HIDDEN WITH NOTHING TO SHOW:', (await page.getByTestId('display-roads').count()) === 0 ? 'OK' : 'FAIL')
  log('DISPLAY NO PENCIL:', (await page.locator('[data-testid=EditRoundedIcon]').count()) === 0 ? 'OK' : 'FAIL')
  log('DISPLAY WEATHER NOT TRUNCATED:', cut.length === 0 ? 'OK' : `FAIL (${cut.join(' | ')})`)
}
// Roads panel with made-up 511WI news (added 26 Dec 2026).
{
  const fetchedAt = new Date().toISOString()
  const news = {
    configured: true,
    events: { available: true, fetchedAt, list: [
      { id: '1', kind: 'incident', roadway: 'I-41', direction: 'Northbound', description: 'Smoke crash. All lanes are blocked.', fullClosure: true, miles: 4.6 },
      { id: '2', kind: 'closure', roadway: 'WIS 76', direction: 'Unknown', description: 'Smoke closure.', fullClosure: true, miles: 3.1 },
      { id: '3', kind: 'closure', roadway: 'WIS 96', direction: 'Unknown', description: 'Smoke extra.', fullClosure: true, miles: 9 },
    ] },
    winter: { available: true, fetchedAt, list: [{ condition: 'Completely Covered', roads: ['I-41', 'WIS 15'] }] },
  }
  await page.route('**/crewtak/roads/alerts', r => r.fulfill({ json: news }))
  await shot('13b-display-roads', '/display', { wait: 4000 })
  const roads = (await page.getByTestId('display-roads').innerText().catch(() => '')).replace(/\s+/g, ' ')
  log('DISPLAY ROADS:', /Completely Covered ?I-41, WIS 15/.test(roads) && /Smoke crash\. All lanes are blocked\./.test(roads) && /\+1 more/.test(roads) ? 'OK' : `FAIL (${roads})`,
    '| credit:', /WisDOT.*©/.test(roads) ? 'OK' : 'FAIL')
  await page.unroute('**/crewtak/roads/alerts')
  await page.goto(`${BASE}/display`)
  await page.waitForTimeout(3000)
}
// Edit straight from the board: tap FF2 phone, pick someone, check it saved.
try {
  await page.getByTestId('display-slot-phone.ff2').locator('[role=button]').click()
  await page.waitForTimeout(700)
  await page.screenshot({ path: `${OUT}/13b-display-phone-picker.png` })
  const who = (await page.locator('[role=dialog] li [role=button]').filter({ hasNotText: /clear/i }).first().locator('.MuiListItemContent-root').innerText()).split('\n')[0].trim()
  await page.locator('[role=dialog] li [role=button]').filter({ hasNotText: /clear/i }).first().click()
  await page.waitForTimeout(1500)
  const row = (await page.getByTestId('display-slot-phone.ff2').innerText().catch(() => '')).replace(/\s+/g, ' ')
  log('DISPLAY EDIT PHONE:', row, '| picked:', who, row.includes(who) ? 'OK' : 'FAIL')
  await page.getByTestId('display-slot-company.5184').locator('[role=button]').click()
  await page.waitForTimeout(700)
  await page.locator('[role=dialog] li [role=button]').filter({ hasNotText: /done/i }).first().click()
  await page.waitForTimeout(800)
  await page.screenshot({ path: `${OUT}/13c-display-rig-picker.png` })
  await page.getByRole('button', { name: /^done$/i }).first().click()
  await page.waitForTimeout(800)
  await page.reload()
  await page.waitForTimeout(4000)
  const ff2 = (await page.getByTestId('display-slot-phone.ff2').innerText().catch(() => '')).replace(/\s+/g, ' ')
  const rig = (await page.getByTestId('display-slot-company.5184').innerText().catch(() => '')).replace(/\s+/g, ' ')
  log('DISPLAY EDIT SAVED (after reload):', ff2, '|', rig, ff2.includes(who) && !/—/.test(rig) ? 'OK' : 'FAIL')
  await shot('13d-display-after-edit', null, { wait: 500 })
} catch (e) {
  log('DISPLAY EDIT flow failed:', e.message)
}
// Dinner from the board: Day 2 cooks and description.
try {
  await page.getByTestId('display-dinner-2-cooks').click()
  await page.waitForTimeout(600)
  await page.locator('[role=dialog] li [role=button]').filter({ hasNotText: /done/i }).first().click()
  await page.waitForTimeout(600)
  await page.getByRole('button', { name: /^done$/i }).first().click()
  await page.waitForTimeout(600)
  await page.getByTestId('display-dinner-2-note').click()
  await page.waitForTimeout(600)
  await page.locator('[role=dialog] input').fill('Burgers and fries')
  await page.screenshot({ path: `${OUT}/13e-display-dinner-note.png` })
  await page.getByRole('button', { name: /^save$/i }).click()
  await page.waitForTimeout(1500)
  await page.reload()
  await page.waitForTimeout(4000)
  const cooks2 = (await page.getByTestId('display-dinner-2-cooks').innerText().catch(() => '')).trim()
  const note2 = (await page.getByTestId('display-dinner-2-note').innerText().catch(() => '')).trim()
  log('DISPLAY EDIT DINNER (after reload):', cooks2, '|', note2, cooks2 !== '—' && note2 === 'Burgers and fries' ? 'OK' : 'FAIL')
  await shot('13f-display-final', null, { wait: 500 })
} catch (e) {
  log('DISPLAY DINNER flow failed:', e.message)
}
await page.setViewportSize({ width: 820, height: 1180 })
await shot('14-display-tablet', '/display', { wait: 3000 })
// Mobile
await page.setViewportSize({ width: 390, height: 844 })
await shot('15-mobile-tasks', '/tasks')
await shot('16-mobile-create', '/tasks/create', { fullPage: true })
await shot('17-mobile-shift-info', '/shift', { wait: 2500 })
await shot('17b-mobile-aws', '/aws', { wait: 2500 })
await shot('17c-mobile-contacts', '/resources/contacts', { wait: 2500 })
await shot('17d-mobile-policies', '/resources/policies', { wait: 2500 })
await shot('17e-mobile-shopping', '/shopping', { wait: 2500 })
await shot('17f-mobile-garbage', '/garbage', { wait: 2500, fullPage: true })
await page.goto(`${BASE}/garbage`)
await page.waitForTimeout(1500)
await page.getByRole('button', { name: /^add regulated garbage$/i }).click()
await shot('17g-mobile-garbage-form', null, { wait: 500 })
await shot('17i-mobile-extinguishers', '/extinguishers', { wait: 2500, fullPage: true })
await shot('17h-mobile-history', '/history', { wait: 2500 })

// Words that should not appear anywhere now.
const forbidden = ['Sub Account', 'Sub account', 'Primary Account', 'Managed Accounts', 'Recent Activities', 'Send nudge', 'Circle', 'circle', 'NFC', 'Privacy Policy', 'Terms of', 'Priority', 'Labels', 'Points', 'Notifications', 'Require approval', 'Things', 'Adaptive', 'Yearly', 'Donetick', 'Attachment', 'Privacy settings', 'Scheduling']
for (const f of fs.readdirSync(OUT).filter(f => f.endsWith('.txt'))) {
  const txt = fs.readFileSync(`${OUT}/${f}`, 'utf8')
  const hits = forbidden.filter(w => txt.includes(w))
  if (hits.length) log(`TEXT CHECK ${f}: contains ${hits.join(', ')}`)
}
log('console errors:', consoleErrors.length)
consoleErrors.slice(0, 40).forEach(e => log('  ', e.slice(0, 300)))

await browser.close()

