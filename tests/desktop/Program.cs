using System.IO;
using System.Text.Json;
using RuleRelay.Desktop;

var login = JsonSerializer.Deserialize<TestLogin>(await Console.In.ReadToEndAsync())!;
var invite = InvitationLinks.Decode(login.Invitation);
using var identity = await AccountLogin.Discover(invite.Address);
if (identity.Fingerprint != login.Fingerprint || identity.Host != invite.TlsServerName)
    throw new InvalidDataException("Unexpected identity");
var reply = await AccountLogin.Authenticate(invite.Address, identity, login.Username, login.Password);
if (invite.Token == reply.Token || reply.Version != InvitationLinks.RulesHash(invite.Rules))
    throw new InvalidDataException("Invalid device login");
var profile = new DesktopSettings();
profile.Client.Credential.Token = reply.Token;
profile.Client.Snapshot = reply.Rules;
var store = new SettingsStore(login.Directory);
store.Save(profile);
if (store.Load().Client.Credential.Token != reply.Token)
    throw new InvalidDataException("DPAPI persistence failed");
Console.Write(reply.Token);
record TestLogin(string Invitation, string Fingerprint, string Username, string Password, string Directory);
