package jellyfin

import (
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
)

type configValueKind uint8

// ConfigValidationError represents a user-facing configuration patch validation error.
type ConfigValidationError struct {
	msg string
}

func (e ConfigValidationError) Error() string { return e.msg }

func configValidationErrorf(format string, args ...any) error {
	return ConfigValidationError{msg: fmt.Sprintf(format, args...)}
}

const (
	kindAny configValueKind = iota
	kindBool
	kindInt
	kindNumber
	kindString
	kindArray
	kindObject
)

type configFieldSpec struct {
	kind     configValueKind
	nullable bool
	children map[string]configFieldSpec
}

func reqField(k configValueKind) configFieldSpec {
	return configFieldSpec{kind: k}
}

func optField(k configValueKind) configFieldSpec {
	return configFieldSpec{kind: k, nullable: true}
}

var serverSectionSchemas = map[string]map[string]configFieldSpec{
	"branding": {
		"CustomCss":           optField(kindString),
		"LoginDisclaimer":     optField(kindString),
		"SplashscreenEnabled": reqField(kindBool),
	},
	"database": {
		"CustomProviderOptions": {
			kind:     kindObject,
			nullable: true,
			children: map[string]configFieldSpec{
				"ConnectionString": reqField(kindString),
				"Options":          reqField(kindArray),
				"PluginAssembly":   reqField(kindString),
				"PluginName":       reqField(kindString),
			},
		},
		"DatabaseType":    reqField(kindString),
		"LockingBehavior": reqField(kindString),
	},
	"encoding": {
		"AllowAv1Encoding":  reqField(kindBool),
		"AllowHevcEncoding": reqField(kindBool),
		"AllowOnDemandMetadataBasedKeyframeExtractionForExtensions": optField(kindArray),
		"DeinterlaceDoubleRate":              reqField(kindBool),
		"DeinterlaceMethod":                  reqField(kindString),
		"DownMixAudioBoost":                  reqField(kindNumber),
		"DownMixStereoAlgorithm":             reqField(kindString),
		"EnableAudioVbr":                     reqField(kindBool),
		"EnableDecodingColorDepth10Hevc":     reqField(kindBool),
		"EnableDecodingColorDepth10HevcRext": reqField(kindBool),
		"EnableDecodingColorDepth10Vp9":      reqField(kindBool),
		"EnableDecodingColorDepth12HevcRext": reqField(kindBool),
		"EnableEnhancedNvdecDecoder":         reqField(kindBool),
		"EnableFallbackFont":                 reqField(kindBool),
		"EnableHardwareEncoding":             reqField(kindBool),
		"EnableIntelLowPowerH264HwEncoder":   reqField(kindBool),
		"EnableIntelLowPowerHevcHwEncoder":   reqField(kindBool),
		"EnableSegmentDeletion":              reqField(kindBool),
		"EnableSubtitleExtraction":           reqField(kindBool),
		"EnableThrottling":                   reqField(kindBool),
		"EnableTonemapping":                  reqField(kindBool),
		"EnableVideoToolboxTonemapping":      reqField(kindBool),
		"EnableVppTonemapping":               reqField(kindBool),
		"EncoderAppPath":                     optField(kindString),
		"EncoderAppPathDisplay":              optField(kindString),
		"EncoderPreset":                      reqField(kindString),
		"EncodingThreadCount":                reqField(kindInt),
		"FallbackFontPath":                   optField(kindString),
		"H264Crf":                            reqField(kindInt),
		"H265Crf":                            reqField(kindInt),
		"HardwareAccelerationType":           reqField(kindString),
		"HardwareDecodingCodecs":             optField(kindArray),
		"HlsAudioSeekStrategy":               reqField(kindString),
		"MaxMuxingQueueSize":                 reqField(kindInt),
		"PreferSystemNativeHwDecoder":        reqField(kindBool),
		"QsvDevice":                          optField(kindString),
		"SegmentKeepSeconds":                 reqField(kindInt),
		"SubtitleExtractionTimeoutMinutes":   reqField(kindInt),
		"ThrottleDelaySeconds":               reqField(kindInt),
		"TonemappingAlgorithm":               reqField(kindString),
		"TonemappingDesat":                   reqField(kindNumber),
		"TonemappingMode":                    reqField(kindString),
		"TonemappingParam":                   reqField(kindNumber),
		"TonemappingPeak":                    reqField(kindNumber),
		"TonemappingRange":                   reqField(kindString),
		"TranscodingTempPath":                optField(kindString),
		"VaapiDevice":                        optField(kindString),
		"VppTonemappingBrightness":           reqField(kindNumber),
		"VppTonemappingContrast":             reqField(kindNumber),
	},
	"livetv": {
		"EnableOriginalAudioWithEncodedRecordings": reqField(kindBool),
		"EnableRecordingSubfolders":                reqField(kindBool),
		"GuideDays":                                optField(kindInt),
		"ListingProviders":                         optField(kindArray),
		"MediaLocationsCreated":                    optField(kindArray),
		"MovieRecordingPath":                       optField(kindString),
		"PostPaddingSeconds":                       reqField(kindInt),
		"PrePaddingSeconds":                        reqField(kindInt),
		"RecordingPath":                            optField(kindString),
		"RecordingPostProcessor":                   optField(kindString),
		"RecordingPostProcessorArguments":          optField(kindString),
		"SaveRecordingImages":                      reqField(kindBool),
		"SaveRecordingNFO":                         reqField(kindBool),
		"SeriesRecordingPath":                      optField(kindString),
		"TunerHosts":                               optField(kindArray),
	},
	"metadata": {
		"UseFileCreationTimeForDateAdded": reqField(kindBool),
	},
	"network": {
		"AutoDiscovery":                     reqField(kindBool),
		"BaseUrl":                           reqField(kindString),
		"CertificatePassword":               reqField(kindString),
		"CertificatePath":                   reqField(kindString),
		"EnableHttps":                       reqField(kindBool),
		"EnableIPv4":                        reqField(kindBool),
		"EnableIPv6":                        reqField(kindBool),
		"EnablePublishedServerUriByRequest": reqField(kindBool),
		"EnableRemoteAccess":                reqField(kindBool),
		"EnableUPnP":                        reqField(kindBool),
		"IgnoreVirtualInterfaces":           reqField(kindBool),
		"InternalHttpPort":                  reqField(kindInt),
		"InternalHttpsPort":                 reqField(kindInt),
		"IsRemoteIPFilterBlacklist":         reqField(kindBool),
		"KnownProxies":                      reqField(kindArray),
		"LocalNetworkAddresses":             reqField(kindArray),
		"LocalNetworkSubnets":               reqField(kindArray),
		"PublicHttpPort":                    reqField(kindInt),
		"PublicHttpsPort":                   reqField(kindInt),
		"PublishedServerUriBySubnet":        reqField(kindArray),
		"RemoteIPFilter":                    reqField(kindArray),
		"RequireHttps":                      reqField(kindBool),
		"VirtualInterfaceNames":             reqField(kindArray),
	},
	"xbmcmetadata": {
		"EnableExtraThumbsDuplication": reqField(kindBool),
		"EnablePathSubstitution":       reqField(kindBool),
		"ReleaseDateFormat":            reqField(kindString),
		"SaveImagePathsInNfo":          reqField(kindBool),
		"UserId":                       optField(kindString),
	},
}

var serverRootConfigSchema = map[string]configFieldSpec{
	"ActivityLogRetentionDays":            optField(kindInt),
	"AllowClientLogUpload":                reqField(kindBool),
	"CachePath":                           optField(kindString),
	"CacheSize":                           optField(kindInt),
	"CastReceiverApplications":            reqField(kindArray),
	"ChapterImageResolution":              reqField(kindString),
	"CodecsUsed":                          reqField(kindArray),
	"ContentTypes":                        reqField(kindArray),
	"CorsHosts":                           reqField(kindArray),
	"DisableLiveTvChannelUserDataName":    reqField(kindBool),
	"DisplaySpecialsWithinSeasons":        reqField(kindBool),
	"DummyChapterDuration":                reqField(kindInt),
	"EnableCaseSensitiveItemIds":          reqField(kindBool),
	"EnableExternalContentInSuggestions":  reqField(kindBool),
	"EnableFolderView":                    reqField(kindBool),
	"EnableGroupingMoviesIntoCollections": reqField(kindBool),
	"EnableGroupingShowsIntoCollections":  reqField(kindBool),
	"EnableLegacyAuthorization":           reqField(kindBool),
	"EnableMetrics":                       reqField(kindBool),
	"EnableNormalizedItemByNameIds":       reqField(kindBool),
	"EnableSlowResponseWarning":           reqField(kindBool),
	"ImageExtractionTimeoutMs":            reqField(kindInt),
	"ImageSavingConvention":               reqField(kindString),
	"InactiveSessionThreshold":            reqField(kindInt),
	"IsPortAuthorized":                    reqField(kindBool),
	"IsStartupWizardCompleted":            reqField(kindBool),
	"LibraryMetadataRefreshConcurrency":   reqField(kindInt),
	"LibraryMonitorDelay":                 reqField(kindInt),
	"LibraryScanFanoutConcurrency":        reqField(kindInt),
	"LibraryUpdateDuration":               reqField(kindInt),
	"LogFileRetentionDays":                reqField(kindInt),
	"MaxAudiobookResume":                  reqField(kindInt),
	"MaxResumePct":                        reqField(kindInt),
	"MetadataCountryCode":                 optField(kindString),
	"MetadataOptions":                     reqField(kindArray),
	"MetadataPath":                        optField(kindString),
	"MinAudiobookResume":                  reqField(kindInt),
	"MinResumeDurationSeconds":            reqField(kindInt),
	"MinResumePct":                        reqField(kindInt),
	"ParallelImageEncodingLimit":          reqField(kindInt),
	"PathSubstitutions":                   reqField(kindArray),
	"PluginRepositories":                  reqField(kindArray),
	"PreferredMetadataLanguage":           optField(kindString),
	"PreviousVersion":                     optField(kindString),
	"PreviousVersionStr":                  optField(kindString),
	"QuickConnectAvailable":               reqField(kindBool),
	"RemoteClientBitrateLimit":            reqField(kindInt),
	"SaveMetadataHidden":                  reqField(kindBool),
	"ServerName":                          optField(kindString),
	"SkipDeserializationForBasicTypes":    reqField(kindBool),
	"SlowResponseThresholdMs":             reqField(kindInt),
	"SortRemoveCharacters":                reqField(kindArray),
	"SortRemoveWords":                     reqField(kindArray),
	"SortReplaceCharacters":               reqField(kindArray),
	"TrickplayOptions": {
		kind:     kindObject,
		nullable: false,
		children: map[string]configFieldSpec{
			"EnableHwAcceleration":         reqField(kindBool),
			"EnableHwEncoding":             reqField(kindBool),
			"EnableKeyFrameOnlyExtraction": reqField(kindBool),
			"Interval":                     reqField(kindInt),
			"JpegQuality":                  reqField(kindInt),
			"ProcessPriority":              reqField(kindString),
			"ProcessThreads":               reqField(kindInt),
			"Qscale":                       reqField(kindInt),
			"ScanBehavior":                 reqField(kindString),
			"TileHeight":                   reqField(kindInt),
			"TileWidth":                    reqField(kindInt),
			"WidthResolutions":             reqField(kindArray),
		},
	},
	"UICulture": optField(kindString),
}

var serverRootConfigKeys = sortedSpecKeys(serverRootConfigSchema)

var userConfigurationSchema = map[string]configFieldSpec{
	"AudioLanguagePreference":    optField(kindString),
	"CastReceiverId":             optField(kindString),
	"DisplayCollectionsView":     reqField(kindBool),
	"DisplayMissingEpisodes":     reqField(kindBool),
	"EnableLocalPassword":        reqField(kindBool),
	"EnableNextEpisodeAutoPlay":  reqField(kindBool),
	"GroupedFolders":             reqField(kindArray),
	"HidePlayedInLatest":         reqField(kindBool),
	"LatestItemsExcludes":        reqField(kindArray),
	"MyMediaExcludes":            reqField(kindArray),
	"OrderedViews":               reqField(kindArray),
	"PlayDefaultAudioTrack":      reqField(kindBool),
	"RememberAudioSelections":    reqField(kindBool),
	"RememberSubtitleSelections": reqField(kindBool),
	"SubtitleLanguagePreference": optField(kindString),
	"SubtitleMode":               reqField(kindString),
}

var userPolicySchema = map[string]configFieldSpec{
	"AccessSchedules":                  reqField(kindArray),
	"AllowedTags":                      reqField(kindArray),
	"AuthenticationProviderId":         reqField(kindString),
	"BlockUnratedItems":                optField(kindArray),
	"BlockedChannels":                  optField(kindArray),
	"BlockedMediaFolders":              optField(kindArray),
	"BlockedTags":                      reqField(kindArray),
	"EnableAllChannels":                reqField(kindBool),
	"EnableAllDevices":                 reqField(kindBool),
	"EnableAllFolders":                 reqField(kindBool),
	"EnableAudioPlaybackTranscoding":   reqField(kindBool),
	"EnableCollectionManagement":       reqField(kindBool),
	"EnableContentDeletion":            reqField(kindBool),
	"EnableContentDeletionFromFolders": optField(kindArray),
	"EnableContentDownloading":         reqField(kindBool),
	"EnableLiveTvAccess":               reqField(kindBool),
	"EnableLiveTvManagement":           reqField(kindBool),
	"EnableLyricManagement":            reqField(kindBool),
	"EnableMediaConversion":            reqField(kindBool),
	"EnableMediaPlayback":              reqField(kindBool),
	"EnablePlaybackRemuxing":           reqField(kindBool),
	"EnablePublicSharing":              reqField(kindBool),
	"EnableRemoteAccess":               reqField(kindBool),
	"EnableRemoteControlOfOtherUsers":  reqField(kindBool),
	"EnableSharedDeviceControl":        reqField(kindBool),
	"EnableSubtitleManagement":         reqField(kindBool),
	"EnableSyncTranscoding":            reqField(kindBool),
	"EnableUserPreferenceAccess":       reqField(kindBool),
	"EnableVideoPlaybackTranscoding":   reqField(kindBool),
	"EnabledChannels":                  optField(kindArray),
	"EnabledDevices":                   optField(kindArray),
	"EnabledFolders":                   optField(kindArray),
	"ForceRemoteSourceTranscoding":     reqField(kindBool),
	"InvalidLoginAttemptCount":         reqField(kindInt),
	"IsAdministrator":                  reqField(kindBool),
	"IsDisabled":                       reqField(kindBool),
	"IsHidden":                         reqField(kindBool),
	"LoginAttemptsBeforeLockout":       reqField(kindInt),
	"MaxActiveSessions":                reqField(kindInt),
	"MaxParentalRating":                optField(kindInt),
	"MaxParentalSubRating":             optField(kindInt),
	"PasswordResetProviderId":          reqField(kindString),
	"RemoteClientBitrateLimit":         reqField(kindInt),
	"SyncPlayAccess":                   reqField(kindString),
}

// supportedUserPolicyParams maps UserPolicy fields that jellyfin_users also
// exposes as top-level convenience parameters on action=update_policy.
var supportedUserPolicyParams = map[string]string{
	"IsAdministrator":  "is_admin",
	"IsAdmin":          "is_admin",
	"IsDisabled":       "is_disabled",
	"EnableAllFolders": "enable_all_folders",
	"EnabledFolders":   "enabled_folder_ids",
	"EnabledFolderIds": "enabled_folder_ids",
}

var allUserPolicyKeys = []string{
	"AccessSchedules",
	"AllowedTags",
	"AuthenticationProviderId",
	"BlockUnratedItems",
	"BlockedChannels",
	"BlockedMediaFolders",
	"BlockedTags",
	"EnableAllChannels",
	"EnableAllDevices",
	"EnableAllFolders",
	"EnableAudioPlaybackTranscoding",
	"EnableCollectionManagement",
	"EnableContentDeletion",
	"EnableContentDeletionFromFolders",
	"EnableContentDownloading",
	"EnableLiveTvAccess",
	"EnableLiveTvManagement",
	"EnableLyricManagement",
	"EnableMediaConversion",
	"EnableMediaPlayback",
	"EnablePlaybackRemuxing",
	"EnablePublicSharing",
	"EnableRemoteAccess",
	"EnableRemoteControlOfOtherUsers",
	"EnableSharedDeviceControl",
	"EnableSubtitleManagement",
	"EnableSyncTranscoding",
	"EnableUserPreferenceAccess",
	"EnableVideoPlaybackTranscoding",
	"EnabledChannels",
	"EnabledDevices",
	"EnabledFolders",
	"ForceRemoteSourceTranscoding",
	"InvalidLoginAttemptCount",
	"IsAdministrator",
	"IsDisabled",
	"IsHidden",
	"LoginAttemptsBeforeLockout",
	"MaxActiveSessions",
	"MaxParentalRating",
	"MaxParentalSubRating",
	"PasswordResetProviderId",
	"RemoteClientBitrateLimit",
	"SyncPlayAccess",
}

var libraryOptionsSchema = map[string]configFieldSpec{
	"AllowEmbeddedSubtitles":                  reqField(kindString),
	"AutomaticRefreshIntervalDays":            reqField(kindInt),
	"AutomaticallyAddToCollection":            reqField(kindBool),
	"CustomTagDelimiters":                     reqField(kindArray),
	"DelimiterWhitelist":                      reqField(kindArray),
	"DisabledLocalMetadataReaders":            reqField(kindArray),
	"DisabledLyricFetchers":                   reqField(kindArray),
	"DisabledMediaSegmentProviders":           reqField(kindArray),
	"DisabledSubtitleFetchers":                reqField(kindArray),
	"EnableAutomaticSeriesGrouping":           reqField(kindBool),
	"EnableChapterImageExtraction":            reqField(kindBool),
	"EnableEmbeddedEpisodeInfos":              reqField(kindBool),
	"EnableEmbeddedExtrasTitles":              reqField(kindBool),
	"EnableEmbeddedTitles":                    reqField(kindBool),
	"EnableInternetProviders":                 reqField(kindBool),
	"EnableLUFSScan":                          reqField(kindBool),
	"EnablePhotos":                            reqField(kindBool),
	"EnableRealtimeMonitor":                   reqField(kindBool),
	"EnableTrickplayImageExtraction":          reqField(kindBool),
	"Enabled":                                 reqField(kindBool),
	"ExtractChapterImagesDuringLibraryScan":   reqField(kindBool),
	"ExtractTrickplayImagesDuringLibraryScan": reqField(kindBool),
	"LocalMetadataReaderOrder":                optField(kindArray),
	"LyricFetcherOrder":                       reqField(kindArray),
	"MediaSegmentProviderOrder":               reqField(kindArray),
	"MetadataCountryCode":                     optField(kindString),
	"MetadataSavers":                          optField(kindArray),
	"PathInfos":                               reqField(kindArray),
	"PreferNonstandardArtistsTag":             reqField(kindBool),
	"PreferredMetadataLanguage":               optField(kindString),
	"RequirePerfectSubtitleMatch":             reqField(kindBool),
	"SaveLocalMetadata":                       reqField(kindBool),
	"SaveLyricsWithMedia":                     reqField(kindBool),
	"SaveSubtitlesWithMedia":                  reqField(kindBool),
	"SaveTrickplayWithMedia":                  reqField(kindBool),
	"SeasonZeroDisplayName":                   reqField(kindString),
	"SkipSubtitlesIfAudioTrackMatches":        reqField(kindBool),
	"SkipSubtitlesIfEmbeddedSubtitlesPresent": reqField(kindBool),
	"SubtitleDownloadLanguages":               optField(kindArray),
	"SubtitleFetcherOrder":                    reqField(kindArray),
	"TypeOptions":                             reqField(kindArray),
	"UseCustomTagDelimiters":                  reqField(kindBool),
}

// ValidServerSectionKeys returns the canonical Jellyfin named configuration section keys.
func ValidServerSectionKeys() []string {
	return []string{"encoding", "network", "branding", "metadata", "livetv", "xbmcmetadata", "database"}
}

// IsKnownServerSectionKey reports whether sectionKey matches one of Jellyfin's
// named configuration sections.
func IsKnownServerSectionKey(sectionKey string) bool {
	_, ok := serverSectionSchemas[strings.ToLower(strings.TrimSpace(sectionKey))]
	return ok
}

// SuggestServerSectionKey returns the closest valid named server configuration
// section key when sectionKey is a close misspelling, or "" otherwise.
func SuggestServerSectionKey(sectionKey string) string {
	if IsKnownServerSectionKey(sectionKey) {
		return ""
	}
	matches := closeConfigKeys(sectionKey, ValidServerSectionKeys())
	if len(matches) == 1 {
		return matches[0]
	}
	return ""
}

// IsRootConfigAliasKey reports whether sectionKey names the root
// ServerConfiguration object (GET/POST /System/Configuration).
func IsRootConfigAliasKey(sectionKey string) bool {
	switch normalizeKeyAlphaNum(sectionKey) {
	case "root", "general", "server", "system", "serverconfiguration", "configuration", "main", "global", "quickconnect":
		return true
	default:
		return false
	}
}

// ValidateServerRootPatch checks that every key in patch exists in Jellyfin's
// root ServerConfiguration (matching case-insensitively) and that each value
// matches the field's JSON kind, returning a canonicalized PascalCase patch.
func ValidateServerRootPatch(current, patch map[string]any) (map[string]any, error) {
	allowed := mergeAllowedSchema(serverRootConfigSchema, current)
	targetLabel := "root ServerConfiguration"
	return validatePatchMap("", allowed, current, patch, targetLabel, func(unknownKey string) error {
		for _, sec := range ValidServerSectionKeys() {
			if canon, ok := matchNormalizedKey(schemaKeySlice(serverSectionSchemas[sec]), unknownKey); ok {
				return configValidationErrorf("Field '%s' belongs to config section '%s', not %s. Call update_config_section with key='%s' and field '%s' to change it.", unknownKey, sec, targetLabel, sec, canon)
			}
		}
		if canon, ok := matchNormalizedKey(allUserPolicyKeys, unknownKey); ok {
			return configValidationErrorf("Field '%s' is a per-user permission (UserPolicy), not a field in %s. Valid fields for 'root': %s.", canon, targetLabel, strings.Join(sortedSpecKeys(allowed), ", "))
		}
		return unknownFieldError(unknownKey, fmt.Sprintf("for %s", targetLabel), "for 'root'", sortedSpecKeys(allowed))
	})
}

// ClassifyServerPatchFields inspects a configuration patch map when key is
// missing or points at root config, returning a single matching section key (when
// every non-root field belongs to one section) and any root ServerConfiguration
// field names found in patch.
func ClassifyServerPatchFields(patch map[string]any) (inferredSection string, rootFields []string) {
	if len(patch) == 0 {
		return "", nil
	}
	sectionHits := make(map[string]int)
	matchedNonRoot := 0
	for _, pk := range sortedMapKeys(patch) {
		if canon, ok := matchNormalizedKey(serverRootConfigKeys, pk); ok {
			rootFields = append(rootFields, canon)
			continue
		}
		var hitSec string
		for _, sec := range ValidServerSectionKeys() {
			if _, ok := matchNormalizedKey(schemaKeySlice(serverSectionSchemas[sec]), pk); ok {
				hitSec = sec
				break
			}
		}
		if hitSec != "" {
			sectionHits[hitSec]++
			matchedNonRoot++
		}
	}
	if matchedNonRoot > 0 && len(sectionHits) == 1 {
		for sec := range sectionHits {
			inferredSection = sec
		}
	}
	return inferredSection, rootFields
}

// ValidateServerSectionPatch checks that every key in patch exists in the named
// Jellyfin configuration section (matching case-insensitively) and that each
// value matches the field's JSON kind, returning a canonicalized patch with
// Jellyfin's PascalCase property names.
func ValidateServerSectionPatch(sectionKey string, current, patch map[string]any) (map[string]any, error) {
	secLower := strings.ToLower(strings.TrimSpace(sectionKey))
	allowed := mergeAllowedSchema(serverSectionSchemas[secLower], current)
	if len(allowed) == 0 {
		return patch, nil
	}
	targetLabel := fmt.Sprintf("config section '%s'", sectionKey)
	return validatePatchMap("", allowed, current, patch, targetLabel, func(unknownKey string) error {
		for _, otherSec := range ValidServerSectionKeys() {
			if otherSec == secLower {
				continue
			}
			if canon, ok := matchNormalizedKey(schemaKeySlice(serverSectionSchemas[otherSec]), unknownKey); ok {
				return configValidationErrorf("Field '%s' belongs to config section '%s', not '%s'. Call update_config_section with key='%s' and field '%s' to change it.", unknownKey, otherSec, sectionKey, otherSec, canon)
			}
		}
		if canon, ok := matchNormalizedKey(serverRootConfigKeys, unknownKey); ok {
			if _, allRoot := ClassifyServerPatchFields(patch); len(allRoot) > 1 {
				return configValidationErrorf("Fields '%s' are general server settings (shown by get_config), not fields in %s. Call update_config_section with key='root' to update '%s'.", strings.Join(allRoot, ", "), targetLabel, strings.Join(allRoot, ", "))
			}
			return configValidationErrorf("Field '%s' is a general server setting (shown by get_config), not a field in %s. Call update_config_section with key='root' and field '%s' to change it.", unknownKey, targetLabel, canon)
		}
		if canon, ok := matchNormalizedKey(allUserPolicyKeys, unknownKey); ok {
			return configValidationErrorf("Field '%s' is a per-user permission (UserPolicy), not a field in %s. Valid fields for '%s': %s.", canon, targetLabel, sectionKey, strings.Join(sortedSpecKeys(allowed), ", "))
		}
		return unknownFieldError(unknownKey, fmt.Sprintf("for %s", targetLabel), fmt.Sprintf("for '%s'", sectionKey), sortedSpecKeys(allowed))
	})
}

// ValidateUserConfigPatch checks a raw UserConfiguration patch against
// Jellyfin's UserConfiguration fields and any additional fields in current.
// Policy keys receive an actionable message pointing either to update_policy
// (when supported) or stating the tool's policy scope.
func ValidateUserConfigPatch(current, patch map[string]any) (map[string]any, error) {
	allowed := mergeAllowedSchema(userConfigurationSchema, current)
	return validatePatchMap("", allowed, current, patch, "UserConfiguration", func(unknownKey string) error {
		switch normalizeKeyAlphaNum(unknownKey) {
		case "subtitlelanguage":
			return configValidationErrorf("Field '%s' is a top-level update_config parameter, not a key inside config. Pass subtitle_language directly on update_config (or use 'SubtitleLanguagePreference' inside config).", unknownKey)
		case "audiolanguage":
			return configValidationErrorf("Field '%s' is a top-level update_config parameter, not a key inside config. Pass audio_language directly on update_config (or use 'AudioLanguagePreference' inside config).", unknownKey)
		case "playdefaultaudio":
			return configValidationErrorf("Field '%s' is a top-level update_config parameter, not a key inside config. Pass play_default_audio directly on update_config (or use 'PlayDefaultAudioTrack' inside config).", unknownKey)
		}
		if param, canon, ok := matchSupportedPolicyParam(unknownKey); ok {
			return configValidationErrorf("Field '%s' is a user permission, not a UserConfiguration preference. Use action='update_policy' with %s instead (for '%s'); nothing changed.", unknownKey, param, canon)
		}
		if canon, ok := matchNormalizedKey(allUserPolicyKeys, unknownKey); ok {
			return configValidationErrorf("Field '%s' is a user permission (UserPolicy), not a UserConfiguration preference. Use action='update_policy' with policy={'%s': ...} instead; nothing changed.", unknownKey, canon)
		}
		return unknownFieldError(unknownKey, "for UserConfiguration", "", sortedSpecKeys(allowed))
	})
}

// ValidateUserPolicyPatch checks a raw UserPolicy patch against Jellyfin's
// UserPolicy fields and any additional fields in current, canonicalizing keys
// to PascalCase and rejecting preference or unknown keys.
func ValidateUserPolicyPatch(current, patch map[string]any) (map[string]any, error) {
	allowed := mergeAllowedSchema(userPolicySchema, current)
	return validatePatchMap("", allowed, current, patch, "UserPolicy", func(unknownKey string) error {
		switch normalizeKeyAlphaNum(unknownKey) {
		case "isadmin":
			return configValidationErrorf("Unknown field '%s' for UserPolicy. Did you mean 'IsAdministrator' (or top-level is_admin)? Nothing changed.", unknownKey)
		case "enabledfolderids":
			return configValidationErrorf("Unknown field '%s' for UserPolicy. Did you mean 'EnabledFolders' (or top-level enabled_folder_ids)? Nothing changed.", unknownKey)
		}
		if canon, ok := matchNormalizedKey(schemaKeySlice(userConfigurationSchema), unknownKey); ok {
			return configValidationErrorf("Field '%s' is a UserConfiguration preference, not a UserPolicy permission. Use action='update_config' with config={'%s': ...} instead; nothing changed.", unknownKey, canon)
		}
		return unknownFieldError(unknownKey, "for UserPolicy", "", sortedSpecKeys(allowed))
	})
}

// RejectPolicyConfigArg explains why action=update_policy doesn't accept a raw
// config object, pointing UserPolicy keys to policy={...} or top-level params.
func RejectPolicyConfigArg(rawConfig any) string {
	if m, ok := AsConfigMap(rawConfig); ok {
		for _, k := range sortedMapKeys(m) {
			if param, _, supported := matchSupportedPolicyParam(k); supported {
				return fmt.Sprintf("update_policy doesn't accept config; nothing changed. Pass %s or policy={...} directly to update_policy.", param)
			}
			if canon, isPolicy := matchNormalizedKey(allUserPolicyKeys, k); isPolicy {
				return fmt.Sprintf("update_policy doesn't accept config; nothing changed. Pass policy={'%s': ...} to update_policy instead.", canon)
			}
		}
	}
	return "update_policy doesn't accept config; nothing changed. Pass policy={...}, is_admin, is_disabled, enable_all_folders, or enabled_folder_ids for permissions, or use action='update_config' with config for UserConfiguration preferences."
}

// HasPathInfosKey reports whether patch attempts to edit LibraryOptions.PathInfos.
func HasPathInfosKey(patch map[string]any) bool {
	for k := range patch {
		if normalizeKeyAlphaNum(k) == "pathinfos" {
			return true
		}
	}
	return false
}

// ValidateLibraryOptionsPatch checks a LibraryOptions patch against Jellyfin's
// LibraryOptions schema and any additional fields in current.
func ValidateLibraryOptionsPatch(folderName string, current, patch map[string]any) (map[string]any, error) {
	if HasPathInfosKey(patch) {
		return nil, configValidationErrorf("Library folder paths cannot be changed with update_options (PathInfos is managed separately). To move or change a library path, add the new path with action=add_path, remove the old path with action=remove_path, and run action=scan.")
	}
	allowed := mergeAllowedSchema(libraryOptionsSchema, current)
	targetLabel := fmt.Sprintf("LibraryOptions on library '%s'", folderName)
	validKeys := sortedSpecKeys(allowed)
	return validatePatchMap("", allowed, current, patch, targetLabel, func(unknownKey string) error {
		if suggestions := closeConfigKeys(unknownKey, validKeys); len(suggestions) > 0 {
			quoted := make([]string, len(suggestions))
			for i, s := range suggestions {
				quoted[i] = "'" + s + "'"
			}
			joined := strings.Join(quoted, " or ")
			return configValidationErrorf("Unknown field '%s' for %s. Did you mean %s? Tell the user '%s' is not a valid LibraryOptions field before previewing %s (or pass folder_name=%q to list_folders to inspect all fields).", unknownKey, targetLabel, joined, unknownKey, joined, folderName)
		}
		return unknownFieldError(unknownKey, fmt.Sprintf("for %s", targetLabel), "", validKeys)
	})
}

// ValidatePluginConfigPatch checks a plugin configuration patch against the
// plugin's current configuration object when current is non-empty.
func ValidatePluginConfigPatch(pluginName string, current, patch map[string]any) (map[string]any, error) {
	if len(current) == 0 {
		return patch, nil
	}
	allowed := mergeAllowedSchema(nil, current)
	targetLabel := fmt.Sprintf("configuration for plugin '%s'", pluginName)
	return validatePatchMap("", allowed, current, patch, targetLabel, func(unknownKey string) error {
		return unknownFieldError(unknownKey, fmt.Sprintf("in %s", targetLabel), "", sortedSpecKeys(allowed))
	})
}

func mergeAllowedSchema(base map[string]configFieldSpec, current map[string]any) map[string]configFieldSpec {
	out := make(map[string]configFieldSpec, len(base)+len(current))
	for k, spec := range base {
		out[k] = spec
	}
	for k, v := range current {
		canon := k
		for existing := range out {
			if strings.EqualFold(existing, k) {
				canon = existing
				break
			}
		}
		if spec, exists := out[canon]; exists {
			if subMap, ok := v.(map[string]any); ok && len(subMap) > 0 {
				spec.children = mergeAllowedSchema(spec.children, subMap)
				out[canon] = spec
			}
			continue
		}
		out[canon] = inferConfigFieldSpec(v)
	}
	return out
}

func inferConfigFieldSpec(v any) configFieldSpec {
	if v == nil {
		return configFieldSpec{kind: kindAny, nullable: true}
	}
	switch val := v.(type) {
	case bool:
		return reqField(kindBool)
	case int, int64:
		return reqField(kindInt)
	case float64:
		return reqField(kindNumber)
	case string:
		return reqField(kindString)
	case map[string]any:
		var children map[string]configFieldSpec
		if len(val) > 0 {
			children = mergeAllowedSchema(nil, val)
		}
		return configFieldSpec{kind: kindObject, children: children}
	default:
		if reflect.TypeOf(v).Kind() == reflect.Slice {
			return reqField(kindArray)
		}
		return reqField(kindAny)
	}
}

func validatePatchMap(
	prefix string,
	allowed map[string]configFieldSpec,
	current map[string]any,
	patch map[string]any,
	targetLabel string,
	onUnknown func(unknownKey string) error,
) (map[string]any, error) {
	canonical := make(map[string]any, len(patch))
	allowedKeys := sortedSpecKeys(allowed)
	for _, pk := range sortedMapKeys(patch) {
		pv := patch[pk]
		fullKey := pk
		if prefix != "" {
			fullKey = prefix + "." + pk
		}
		canon, ok := matchCaseInsensitive(allowedKeys, pk)
		if !ok {
			if prefix == "" && onUnknown != nil {
				return nil, onUnknown(pk)
			}
			return nil, unknownFieldError(fullKey, fmt.Sprintf("in %s", targetLabel), "", allowedKeys)
		}
		spec := allowed[canon]
		if err := checkConfigValueKind(fullKey, targetLabel, spec, pv); err != nil {
			return nil, err
		}
		if pvMap, isMap := pv.(map[string]any); isMap && len(pvMap) > 0 && len(spec.children) > 0 {
			var curSub map[string]any
			if current != nil {
				curKey := matchingConfigKey(current, canon)
				curSub, _ = current[curKey].(map[string]any)
			}
			subPatch, err := validatePatchMap(canon, spec.children, curSub, pvMap, targetLabel, nil)
			if err != nil {
				return nil, err
			}
			canonical[canon] = subPatch
			continue
		}
		canonical[canon] = pv
	}
	return canonical, nil
}

func checkConfigValueKind(fieldName, targetLabel string, spec configFieldSpec, v any) error {
	if spec.kind == kindAny {
		return nil
	}
	if v == nil {
		if spec.nullable {
			return nil
		}
		return configValidationErrorf("Field '%s' in %s expects %s, got null. Nothing changed.", fieldName, targetLabel, describeExpectedKind(spec.kind))
	}
	switch spec.kind {
	case kindBool:
		if _, ok := v.(bool); ok {
			return nil
		}
	case kindInt:
		switch n := v.(type) {
		case int, int64:
			return nil
		case float64:
			if !math.IsNaN(n) && !math.IsInf(n, 0) && n == math.Trunc(n) {
				return nil
			}
		}
	case kindNumber:
		switch n := v.(type) {
		case int, int64:
			return nil
		case float64:
			if !math.IsNaN(n) && !math.IsInf(n, 0) {
				return nil
			}
		}
	case kindString:
		if _, ok := v.(string); ok {
			return nil
		}
	case kindArray:
		if reflect.TypeOf(v).Kind() == reflect.Slice {
			return nil
		}
	case kindObject:
		if _, ok := v.(map[string]any); ok {
			return nil
		}
	}
	return configValidationErrorf("Field '%s' in %s expects %s, got %s. Nothing changed.", fieldName, targetLabel, describeExpectedKind(spec.kind), describeActualValue(v))
}

func describeExpectedKind(k configValueKind) string {
	switch k {
	case kindBool:
		return "a boolean (true or false)"
	case kindInt:
		return "an integer"
	case kindNumber:
		return "a number"
	case kindString:
		return "a string"
	case kindArray:
		return "an array"
	case kindObject:
		return "a JSON object"
	default:
		return "a valid value"
	}
}

func describeActualValue(v any) string {
	if v == nil {
		return "null"
	}
	switch val := v.(type) {
	case bool:
		return fmt.Sprintf("boolean (%t)", val)
	case string:
		return fmt.Sprintf("string (%q)", Truncate(val, 30))
	case float64, int, int64:
		return fmt.Sprintf("number (%v)", val)
	case map[string]any:
		return "JSON object"
	default:
		if reflect.TypeOf(v).Kind() == reflect.Slice {
			return "array"
		}
		return fmt.Sprintf("%T", v)
	}
}

func matchCaseInsensitive(sortedKeys []string, query string) (string, bool) {
	for _, k := range sortedKeys {
		if k == query {
			return k, true
		}
	}
	for _, k := range sortedKeys {
		if strings.EqualFold(k, query) {
			return k, true
		}
	}
	return "", false
}

func normalizeKeyAlphaNum(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func matchNormalizedKey(candidates []string, query string) (string, bool) {
	norm := normalizeKeyAlphaNum(query)
	if norm == "" {
		return "", false
	}
	for _, c := range candidates {
		if strings.EqualFold(c, query) {
			return c, true
		}
	}
	for _, c := range candidates {
		if normalizeKeyAlphaNum(c) == norm {
			return c, true
		}
	}
	return "", false
}

func matchSupportedPolicyParam(query string) (param string, canon string, ok bool) {
	keys := make([]string, 0, len(supportedUserPolicyParams))
	for k := range supportedUserPolicyParams {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if matched, found := matchNormalizedKey(keys, query); found {
		canonicalPolicy := matched
		switch matched {
		case "IsAdmin":
			canonicalPolicy = "IsAdministrator"
		case "EnabledFolderIds":
			canonicalPolicy = "EnabledFolders"
		}
		return supportedUserPolicyParams[matched], canonicalPolicy, true
	}
	return "", "", false
}

func unknownFieldError(unknownKey, wherePhrase, validScope string, validKeys []string) error {
	suggestions := closeConfigKeys(unknownKey, validKeys)
	scope := ""
	if validScope != "" {
		scope = " " + validScope
	}
	if len(suggestions) > 0 {
		quoted := make([]string, len(suggestions))
		for i, s := range suggestions {
			quoted[i] = "'" + s + "'"
		}
		return configValidationErrorf("Unknown field '%s' %s. Did you mean %s? Valid fields%s: %s.", unknownKey, wherePhrase, strings.Join(quoted, " or "), scope, strings.Join(validKeys, ", "))
	}
	return configValidationErrorf("Unknown field '%s' %s. Valid fields%s: %s.", unknownKey, wherePhrase, scope, strings.Join(validKeys, ", "))
}

func closeConfigKeys(query string, validKeys []string) []string {
	normQ := normalizeKeyAlphaNum(query)
	if normQ == "" {
		return nil
	}
	var exactNorm []string
	for _, k := range validKeys {
		if normalizeKeyAlphaNum(k) == normQ {
			exactNorm = append(exactNorm, k)
		}
	}
	if len(exactNorm) > 0 {
		return exactNorm
	}
	maxDist := max(2, min(4, len(normQ)/4))
	bestDist := maxDist + 1
	var matches []string
	for _, k := range validKeys {
		d := LevenshteinDistance(normQ, normalizeKeyAlphaNum(k))
		if d < bestDist {
			bestDist = d
			matches = []string{k}
		} else if d == bestDist {
			matches = append(matches, k)
		}
	}
	if len(matches) > 3 {
		matches = matches[:3]
	}
	return matches
}

func sortedSpecKeys(m map[string]configFieldSpec) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func schemaKeySlice(m map[string]configFieldSpec) []string {
	return sortedSpecKeys(m)
}

// UnsetServerSectionFields returns sorted known nullable field names for a
// server configuration section that Jellyfin omitted from a GET response.
func UnsetServerSectionFields(sectionKey string, current any) []string {
	spec, ok := serverSectionSchemas[strings.ToLower(strings.TrimSpace(sectionKey))]
	if !ok {
		return nil
	}
	curMap := ToMap(current)
	if curMap == nil {
		return nil
	}
	present := make(map[string]bool, len(curMap))
	for k := range curMap {
		present[strings.ToLower(k)] = true
	}
	var unset []string
	for k, fieldSpec := range spec {
		if fieldSpec.nullable && !present[strings.ToLower(k)] {
			unset = append(unset, k)
		}
	}
	sort.Strings(unset)
	return unset
}
