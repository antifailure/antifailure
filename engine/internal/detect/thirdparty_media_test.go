package detect_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// mediaProvider is one speech or model catalog entry added with its mock pack.
// The Azure entry names wildcard hosts only, so the pack check asks about one
// concrete name per host (concreteHost) and every plain host is checked as it is
// written.
type mediaProvider struct {
	name     string
	hosts    []string
	packages []string
	envHint  string
}

var mediaProviders = []mediaProvider{
	{
		name: "ElevenLabs",
		hosts: []string{
			"api.elevenlabs.io", "api.us.elevenlabs.io", "api.eu.residency.elevenlabs.io",
			"api.in.residency.elevenlabs.io", "api.sg.residency.elevenlabs.io",
		},
		packages: []string{"elevenlabs"},
		envHint:  "ELEVENLABS_API_KEY",
	},
	{
		name:     "Replicate",
		hosts:    []string{"api.replicate.com", "replicate.delivery", "*.replicate.delivery"},
		packages: []string{"replicate"},
		envHint:  "REPLICATE_API_TOKEN",
	},
	{
		name:     "fal",
		hosts:    []string{"queue.fal.run", "fal.run", "v3.fal.media", "fal.media"},
		packages: []string{"@fal-ai/client"},
		envHint:  "FAL_KEY",
	},
	{
		name: "Azure AI Speech",
		hosts: []string{
			"*.tts.speech.microsoft.com", "*.stt.speech.microsoft.com",
			"*.api.cognitive.microsoft.com", "*.cognitiveservices.azure.com",
		},
		packages: []string{"azure-cognitiveservices-speech"},
		envHint:  "AZURE_SPEECH_KEY",
	},
}

func TestThirdParty_MediaProvidersAreDetectedFromADependency(t *testing.T) {
	t.Parallel()
	for _, p := range mediaProviders {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			findings := thirdPartyFindings(t, map[string]string{
				"package.json": `{"dependencies": {"` + p.packages[0] + `": "1.0.0"}}`,
			})
			require.Equal(t, wantMock(p.hosts), hostsFor(findings, p.name),
				"every host of %s is mock, and no other host is claimed", p.name)
		})
	}
}

func TestThirdParty_MediaProvidersAreDetectedFromAnEnvHint(t *testing.T) {
	t.Parallel()
	for _, p := range mediaProviders {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			findings := thirdPartyFindings(t, map[string]string{
				".env.example": p.envHint + "=\n",
			})
			require.Equal(t, wantMock(p.hosts), hostsFor(findings, p.name),
				"an env hint alone is enough to name every host of %s as mock", p.name)
		})
	}
}

// The Azure speech SDK is a cloud package, so a dependency on it must be claimed
// by the catalog rather than reported as a service with no rule.
func TestThirdParty_TheAzureSpeechSDKIsClaimedByTheCatalog(t *testing.T) {
	t.Parallel()
	findings, err := (&detect.ThirdPartyAnalyzer{}).Analyze(context.Background(), newTestRepo(t, map[string]string{
		"package.json": `{"dependencies": {"azure-cognitiveservices-speech": "1.0.0"}}`,
	}))
	require.NoError(t, err)
	for _, f := range findings {
		require.NotEqual(t, "cloud-service.azure.cognitiveservices-speech", f.Subject,
			"the speech SDK has a catalog entry, so it is not an unnamed gap")
	}
}

// Every host of the media entries is answered by a built in pack. A plain host is
// checked as written, and a wildcard host by one name it covers.
func TestThirdParty_EveryHostOfAMediaEntryIsAnsweredByAPack(t *testing.T) {
	t.Parallel()
	packs, err := mockpack.Builtin()
	require.NoError(t, err)
	engine := mockpack.New(packs)

	byName := map[string]catalogEntry{}
	for _, c := range readCatalog(t) {
		byName[c.name] = c
	}
	for _, p := range mediaProviders {
		entry, ok := byName[p.name]
		require.Truef(t, ok, "the catalog has an entry named %s", p.name)
		require.Equal(t, "mock", entry.mode, "%s is mock mode", p.name)
		require.ElementsMatch(t, p.hosts, entry.hosts, "the catalog names the hosts this test expects for %s", p.name)
		for _, host := range entry.hosts {
			require.Truef(t, engine.Handles(concreteHost(host)), "%s names %s, and no built in pack answers it", p.name, host)
		}
	}
}
